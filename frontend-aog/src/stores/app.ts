import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { authApi } from '@/api'
import type { PublicSettings } from '@/types'
import type { PlatformVisibility } from '@/lib/platforms'
import { readStored, removeStored, writeStored } from '@/lib/storage'

export type ToastKind = 'ok' | 'error' | 'info'
export interface Toast {
  id: number
  kind: ToastKind
  text: string
}

export type ThemePref = 'light' | 'dark' | 'system'
const THEME_KEY = 'theme'
/** Backend default for site_subtitle (setting_service.go); never shown to customers. */
const DEFAULT_BACKEND_SUBTITLE = 'Subscription to API Conversion Platform'

export const useAppStore = defineStore('app', () => {
  const settings = ref<PublicSettings | null>(window.__APP_CONFIG__ ?? null)
  const toasts = ref<Toast[]>([])
  /** No injected config and the API fallback failed: config-driven forms must wait. */
  const settingsFailed = ref(false)
  const theme = ref<ThemePref>(readTheme())
  let toastSeq = 0

  const siteName = computed(() => settings.value?.site_name?.trim() || 'CCYou.dev')
  /** Admin-set tagline; the backend's English placeholder default counts as unset. */
  const siteSubtitle = computed(() => {
    const v = settings.value?.site_subtitle?.trim() || ''
    return v === DEFAULT_BACKEND_SUBTITLE ? '' : v
  })
  const invitationCodeHint = computed(() => settings.value?.invitation_code_hint?.trim() || '')
  const siteLogo = computed(() => settings.value?.site_logo?.trim() || '/_aog/favicon.svg')
  const apiBaseUrl = computed(() => settings.value?.api_base_url?.trim() || window.location.origin)
  /** Admin switch for one-time install codes; anything but true (missing, old server) is off. */
  const aitpInstallCodeEnabled = computed(() => settings.value?.aitp_install_code_enabled === true)
  /** Public status page switch; anything but true (missing, old server) hides the link. */
  const statusPageEnabled = computed(() => settings.value?.status_page_enabled === true)
  /** The status page also shows its availability section (the server still answers 404 when off). */
  const statusAvailabilityEnabled = computed(() => statusPageEnabled.value && settings.value?.status_availability_enabled === true)
  /** Antigravity user visibility gate; fail-closed (anything other than true is off). */
  const antigravityVisible = computed(() => settings.value?.antigravity_user_visible_enabled === true)
  /** Grok user visibility gate; fail-closed (anything other than true is off). */
  const grokVisible = computed(() => settings.value?.grok_user_visible_enabled === true)
  const platformVisibility = computed<PlatformVisibility>(() => ({
    antigravity: antigravityVisible.value,
    grok: grokVisible.value
  }))
  /** Community link (Telegram group): only a plain https URL is linked; anything else (absent, '', other schemes) shows nothing. */
  const communityUrl = computed(() => safeCommunityUrl(settings.value?.community_url))
  /**
   * After a key save was refused with KEY_RESALE_DISABLED the cached setting is stale: resale counts as off for
   * every page until a fresh settings read succeeds ('checking' while it runs, 'failed' when it did not answer).
   * Kept here, not in a page, so leaving and re-entering a page never adopts the stale "on" again.
   */
  const resaleHold = ref<'checking' | 'failed' | null>(null)
  /** New keys may be created for resale; anything but true (missing, old server) is off, and so is a held switch. */
  const keyResaleEnabled = computed(() => settings.value?.key_resale_enabled === true && resaleHold.value === null)

  /** Holds resale off and reads the settings again (KEY_RESALE_DISABLED); any successful read lifts the hold. */
  async function recheckResale(): Promise<void> {
    resaleHold.value = 'checking'
    await readSettings()
    if (resaleHold.value === 'checking') resaleHold.value = 'failed'
  }

  /** Reads of the public settings in flight: only the latest one may store its answer (an older one finishing later is dropped). */
  let settingsSeq = 0
  async function loadSettings(force = false): Promise<PublicSettings | null> {
    if (settings.value && !force) return settings.value
    await readSettings()
    return settings.value
  }

  /**
   * Reads the public settings now. True only when this read answered and its answer was stored (a failed read,
   * or one superseded by a newer read, is false: the caller cannot tell from it what the server says now).
   */
  async function readSettings(): Promise<boolean> {
    const seq = ++settingsSeq
    try {
      const fresh = await authApi.publicSettings()
      if (seq !== settingsSeq) return false
      settings.value = fresh
      settingsFailed.value = false
      // A fresh answer is what a held resale switch waits for (whichever caller asked).
      resaleHold.value = null
      return true
    } catch {
      if (seq === settingsSeq) settingsFailed.value = !settings.value
      return false
    }
  }

  function notify(kind: ToastKind, text: string, ms = kind === 'error' ? 6000 : 3200): void {
    const id = ++toastSeq
    toasts.value = [...toasts.value.slice(-3), { id, kind, text }]
    window.setTimeout(() => dismiss(id), ms)
  }

  function dismiss(id: number): void {
    toasts.value = toasts.value.filter((t) => t.id !== id)
  }

  /**
   * Bumped when a write to keys / invitation codes finishes with any outcome (done, refused, unknown). Pages that
   * show figures derived from them (the overview) read again, even if they were opened while the write was running.
   */
  const dataVersion = ref({ keys: 0, invites: 0 })
  function noteDataChanged(kind: 'keys' | 'invites'): void {
    dataVersion.value = { ...dataVersion.value, [kind]: dataVersion.value[kind] + 1 }
  }

  function setTheme(pref: ThemePref): void {
    theme.value = pref
    if (pref === 'system') removeStored(THEME_KEY)
    else writeStored(THEME_KEY, pref)
    applyTheme(pref)
  }

  return {
    settings,
    settingsFailed,
    toasts,
    theme,
    siteName,
    siteSubtitle,
    siteLogo,
    invitationCodeHint,
    apiBaseUrl,
    aitpInstallCodeEnabled,
    statusPageEnabled,
    statusAvailabilityEnabled,
    antigravityVisible,
    grokVisible,
    platformVisibility,
    communityUrl,
    keyResaleEnabled,
    resaleHold,
    recheckResale,
    loadSettings,
    readSettings,
    dataVersion,
    noteDataChanged,
    notify,
    dismiss,
    setTheme
  }
})

/**
 * Defense in depth over the server's own check (service.NormalizeCommunityURL, same rules and the same
 * shared case list): at most 512 UTF-8 bytes; no spaces, control or invisible characters (zero-width, bidi
 * marks, line/paragraph separators, BOM, soft hyphen — refused before trimming) or backslashes; literal
 * "https://", then a non-empty authority without "@"; a host that is ASCII letters, digits, "-" and "." once
 * the browser has converted it, and not an IP address; a port, when given, of 1-65535. Returns the value as
 * stored (ASCII white space trimmed), or null.
 */
const COMMUNITY_URL_BAD_CHAR = /[\s\u0000-\u001f\u007f-\u009f\u00ad\u200b-\u200f\u2028\u2029\ufeff\\]/
const COMMUNITY_URL_INVISIBLE = /[\u00ad\u200b-\u200f\u2028\u2029\ufeff]/
export function safeCommunityUrl(raw: unknown): string | null {
  // Invisible characters anywhere in the raw value (before trimming: String.trim drops U+FEFF / U+2028),
  // then only ASCII white space is trimmed, as on the server.
  if (typeof raw !== 'string' || COMMUNITY_URL_INVISIBLE.test(raw)) return null
  const v = raw.replace(/^[ \t\n\r\f\v]+|[ \t\n\r\f\v]+$/g, '')
  if (!v || new TextEncoder().encode(v).length > 512 || COMMUNITY_URL_BAD_CHAR.test(v) || !v.startsWith('https://')) return null
  const authority = v.slice('https://'.length).split(/[/?#]/, 1)[0]
  if (!authority || authority.includes('@')) return null
  try {
    const u = new URL(v)
    if (u.protocol !== 'https:' || u.username || u.password || !/^[A-Za-z0-9.-]+$/.test(u.hostname)) return null
    // No IP hosts: every IPv4 form the browser accepts ends up as dotted digits here.
    if (/^[0-9.]+$/.test(u.hostname)) return null
    if (u.port && !(Number(u.port) >= 1 && Number(u.port) <= 65535)) return null
    return v
  } catch {
    return null
  }
}

function readTheme(): ThemePref {
  const saved = readStored(THEME_KEY)
  return saved === 'light' || saved === 'dark' ? saved : 'system'
}

/** Shares the classic console's "theme" key so both apps agree. */
export function applyTheme(pref: ThemePref = readTheme()): void {
  const dark = pref === 'dark' || (pref === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.classList.toggle('dark', dark)
  // Native controls (radios, date pickers) follow the app theme even when the OS theme differs (main.css says the
  // same; the inline value also covers the first paint before the stylesheet applies).
  document.documentElement.style.colorScheme = dark ? 'dark' : 'light'
}
