/**
 * Upstream platforms offered in this customer UI and their switch-driven visibility.
 *
 * Claude Code (`anthropic`) and Codex (`openai`) are always offered.
 * Antigravity (`antigravity`) and Grok (`grok`) are fail-closed behind their
 * public-settings switches (`antigravity_user_visible_enabled` and
 * `grok_user_visible_enabled`). Unknown or retired platforms (such as `gemini`)
 * are always rejected.
 */
export type SupportedPlatform = 'anthropic' | 'openai' | 'antigravity' | 'grok'

export interface PlatformVisibility {
  antigravity?: boolean
  grok?: boolean
}

export const PLATFORM_ORDER: readonly SupportedPlatform[] = ['anthropic', 'openai', 'antigravity', 'grok']

export interface PlatformMeta {
  id: SupportedPlatform
  /** Tool name shown in headings, landing, FAQ and plan section headers. */
  displayName: string
  /** Short badge shown beside a key name in the keys list. */
  badge: string
  /** Primary CLI command to launch the tool after AITP setup. */
  launchCommand: string
  /** Optional AITP wrapper command for launching the tool. */
  aitpLaunchCommand?: string
}

export const PLATFORM_META: Record<SupportedPlatform, PlatformMeta> = {
  anthropic: {
    id: 'anthropic',
    displayName: 'Claude Code',
    badge: 'Claude',
    launchCommand: 'claude'
  },
  openai: {
    id: 'openai',
    displayName: 'Codex',
    badge: 'Codex',
    launchCommand: 'codex',
    aitpLaunchCommand: 'aitp codex'
  },
  antigravity: {
    id: 'antigravity',
    displayName: 'Antigravity',
    badge: 'AGY',
    launchCommand: 'agy',
    aitpLaunchCommand: 'aitp agy'
  },
  grok: {
    id: 'grok',
    displayName: 'Grok',
    badge: 'Grok',
    launchCommand: 'grok',
    aitpLaunchCommand: 'aitp grok'
  }
}

export function isSupportedPlatform(platform: string | null | undefined): platform is SupportedPlatform {
  return typeof platform === 'string' && (PLATFORM_ORDER as readonly string[]).includes(platform)
}

export function isAllowedPlatform(platform: string | null | undefined, visibility: PlatformVisibility = {}): platform is SupportedPlatform {
  if (platform === 'anthropic' || platform === 'openai') return true
  if (platform === 'antigravity') return visibility.antigravity === true
  if (platform === 'grok') return visibility.grok === true
  return false
}

export function allowedGroups<T extends { platform?: string | null }>(groups: readonly T[], visibility: PlatformVisibility = {}): T[] {
  return groups.filter((g) => isAllowedPlatform(g.platform, visibility))
}

export function visiblePlatforms(visibility: PlatformVisibility = {}): SupportedPlatform[] {
  return PLATFORM_ORDER.filter((p) => isAllowedPlatform(p, visibility))
}

export function platformMeta(platform: string | null | undefined): PlatformMeta | null {
  return isSupportedPlatform(platform) ? PLATFORM_META[platform] : null
}
