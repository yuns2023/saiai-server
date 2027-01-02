/**
 * Connection instructions for a key across supported coding tools.
 *
 * The site's local client is AITP (github.com/2742zdz/AITP, binary `aitp`).
 * Everything client-specific lives in CLIENT below so a rename or a change to
 * the installer contract is a one-place edit.
 */
import { isSupportedPlatform, type SupportedPlatform } from '@/lib/platforms'

const shellQuote = (v: string) => `'${v.replace(/'/g, "'\\''")}'`
const psQuote = (v: string) => `'${v.replace(/'/g, "''")}'`

/**
 * unix = macOS / Linux (bash); powershell = Windows. The Windows line is wrapped in
 * `powershell -c "..."`, so it runs the same when pasted into CMD or PowerShell.
 */
export type Shell = 'unix' | 'powershell'

type InstallCommand = (root: string, key: string, platform?: SupportedPlatform) => string

/**
 * Where setup.sh / setup.ps1 are downloaded from: aitp.lol (AITP's GitHub Pages site), which serves the
 * latest release's installers after checking them against its signed manifest. The installer then
 * downloads the program from the GitHub release itself.
 */
const INSTALLER_BASE = 'https://aitp.lol'

/**
 * Windows line: `powershell -c "<ps>"`. Inside the double quotes CMD expands %VAR% and an outer
 * PowerShell expands $ and the backtick, so every value put in must be windowsSafe.
 */
const windowsLine = (ps: string) => `powershell -c "${ps}"`

/** Platform-specific mode flag placed before --base-url / -BaseUrl (matches AITP v0.6.1 & server contract). */
const PLATFORM_FLAGS: Record<SupportedPlatform, Record<Shell, string>> = {
  anthropic: { unix: '', powershell: '' },
  openai: { unix: '--codex-only ', powershell: '-CodexOnly ' },
  antigravity: { unix: '--antigravity-only ', powershell: '-AntigravityOnly ' },
  grok: { unix: '--grok-only ', powershell: '-GrokOnly ' }
}

/**
 * One-line install per shell. `root` is the gateway root without /v1. The installer installs aitp, then runs
 * `aitp init` with the platform-appropriate flag and `aitp start`. Keys are [A-Za-z0-9_-] but are quoted anyway.
 */
const INSTALL: Record<Shell, InstallCommand> = {
  unix: (root, key, platform = 'anthropic') =>
    `curl -fsSL ${INSTALLER_BASE}/setup.sh | bash -s -- ${PLATFORM_FLAGS[platform].unix}--base-url ${shellQuote(root)} --api-key ${shellQuote(key)}`,
  // setup.ps1 piped into iex only defines Install-Aitp (AITP 0.1.6+ on aitp.lol).
  powershell: (root, key, platform = 'anthropic') =>
    windowsLine(`irm ${INSTALLER_BASE}/setup.ps1 | iex; Install-Aitp ${PLATFORM_FLAGS[platform].powershell}-BaseUrl ${psQuote(root)} -ApiKey ${psQuote(key)}`)
}

export const CLIENT = {
  /** Name shown to users. */
  displayName: 'AITP',
  installerBase: INSTALLER_BASE,
  /** "What is this / how to uninstall" link. */
  repoUrl: 'https://github.com/2742zdz/AITP',
  uninstallCommand: 'aitp uninstall',
  /** Offer the one-line install command (the only supported setup). */
  oneLineInstall: true,
  install: INSTALL
} as const

/**
 * The gateway root as a URL-serialized absolute http(s) URL (quotes, spaces and
 * other unsafe characters percent-encoded; query and fragment dropped), or
 * null when the base URL is not one. Install commands are only built from this.
 */
export function parseRoot(baseUrl: string): string | null {
  if (/[\r\n]/.test(baseUrl)) return null
  let u: URL
  try {
    u = new URL(baseUrl)
  } catch {
    return null
  }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return null
  u.search = ''
  u.hash = ''
  u.pathname = u.pathname.replace(/\/+$/, '').replace(/\/v1$/, '') || '/'
  return u.href.replace(/\/$/, '')
}

/**
 * Safe inside the Windows line's "...": no quote that would close it, no %VAR% or !VAR! (CMD,
 * delayed expansion) or $var / backtick (PowerShell) expansion, single line.
 */
const windowsSafe = (v: string) => !/["%!$`\r\n]/.test(v)

export interface ConnectSnippet {
  /** One-line AITP install + configure command; null when switched off or the inputs are unsafe. */
  command: string | null
  /** The site's API address is not an absolute http(s) URL, so no install command is offered. */
  badBaseUrl: boolean
}

export interface ConnectOptions {
  /** Offer the one-line install command (defaults to CLIENT.oneLineInstall). */
  oneLine?: boolean
  /** Target platform for platform-specific setup flags (defaults to 'anthropic'). */
  platform?: SupportedPlatform | null
}

export function connectSnippet(rawBaseUrl: string, apiKey: string, shell: Shell, options: ConnectOptions = {}): ConnectSnippet {
  const oneLine = options.oneLine ?? CLIENT.oneLineInstall
  const platform: SupportedPlatform = options.platform && isSupportedPlatform(options.platform) ? options.platform : 'anthropic'
  const safeRoot = parseRoot(rawBaseUrl)
  const keyOk = !/[\r\n]/.test(apiKey) && (shell !== 'powershell' || windowsSafe(apiKey))
  const rootOk = safeRoot !== null && (shell !== 'powershell' || windowsSafe(safeRoot))
  return {
    command: oneLine && safeRoot !== null && rootOk && keyOk ? CLIENT.install[shell](safeRoot, apiKey, platform) : null,
    badBaseUrl: safeRoot === null
  }
}

/** Script an install code redeems to (one per tab). */
export type InstallCodeKind = Shell

export const installCodeKind = (shell: Shell): InstallCodeKind => shell

/** One-time install codes: 12 Crockford base32 characters (the server's alphabet). */
export const isInstallCode = (v: unknown): v is string => typeof v === 'string' && /^[0-9A-HJKMNP-TV-Z]{12}$/.test(v)

/** scheme://host[:port] with nothing a shell would expand (an IPv6 literal's [] is a glob in zsh). */
const plainOrigin = (v: string) => /^https?:\/\/[A-Za-z0-9.-]+(:\d{1,5})?$/.test(v)

/**
 * Short command that redeems a one-time install code: POST <origin>/i/<code> returns the
 * install script for this shell, with the key filled in by the server. `origin` is the
 * page's own origin (the redeem endpoint lives on the Server that serves this page),
 * kept separate from the API root the installer configures.
 */
export function installCodeCommand(shell: Shell, origin: string, code: string): string {
  const url = `${origin}/i/${code}`
  if (shell === 'unix') return `curl -fsSL -X POST ${plainOrigin(origin) ? url : shellQuote(url)} | bash`
  return windowsLine(`irm ${plainOrigin(origin) ? url : psQuote(url)} -Method Post | iex`)
}

/**
 * Install commands requested automatically when opening a setup panel or switching shell tabs, per
 * `${keyId}:${kind}`. Kept for the page's lifetime (not per panel), so closing and opening the panel again
 * does not issue another code: the server allows a few codes per user per window, and a code is never needed
 * twice. Later codes are requested with the button.
 */
const autoInstallCodeClaims = new Set<string>()

/** True the first time `slot` asks for an automatic install command; false afterwards. */
export function claimAutoInstallCode(slot: string): boolean {
  if (autoInstallCodeClaims.has(slot)) return false
  autoInstallCodeClaims.add(slot)
  return true
}

/** Tests only: forget the automatic requests. */
export function resetAutoInstallCodeClaims(): void {
  autoInstallCodeClaims.clear()
}
