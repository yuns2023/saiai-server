import { defineStore } from 'pinia'
import { ref } from 'vue'
import { adminAPI } from '@/api'
import type { CustomMenuItem } from '@/types'

export const useAdminSettingsStore = defineStore('adminSettings', () => {
  const loaded = ref(false)
  const loading = ref(false)

  const readCachedBool = (key: string, defaultValue: boolean): boolean => {
    try {
      const raw = localStorage.getItem(key)
      if (raw === 'true') return true
      if (raw === 'false') return false
    } catch {
      // ignore localStorage failures
    }
    return defaultValue
  }

  const writeCachedBool = (key: string, value: boolean) => {
    try {
      localStorage.setItem(key, value ? 'true' : 'false')
    } catch {
      // ignore localStorage failures
    }
  }

  const readCachedString = (key: string, defaultValue: string): string => {
    try {
      const raw = localStorage.getItem(key)
      if (typeof raw === 'string' && raw.length > 0) return raw
    } catch {
      // ignore localStorage failures
    }
    return defaultValue
  }

  const writeCachedString = (key: string, value: string) => {
    try {
      localStorage.setItem(key, value)
    } catch {
      // ignore localStorage failures
    }
  }

  // Default open, but honor cached value to reduce UI flicker on first paint.
  const opsMonitoringEnabled = ref(readCachedBool('ops_monitoring_enabled_cached', true))
  const opsRealtimeMonitoringEnabled = ref(readCachedBool('ops_realtime_monitoring_enabled_cached', true))
  const opsQueryModeDefault = ref(readCachedString('ops_query_mode_default_cached', 'auto'))
  const customMenuItems = ref<CustomMenuItem[]>([])
  // Stablecoin top-up is configured only on some deployments (ccyou.dev); hide its admin page elsewhere.
  const cryptoPayConfigured = ref(readCachedBool('crypto_pay_configured_cached', false))
  // Hosted self-onboarding is opt-in per site; its review page is listed only while the switch is on.
  const hostedSelfOnboardEnabled = ref(readCachedBool('hosted_self_onboard_enabled_cached', false))
  // Sharing market switch; its earnings page is listed only while it is on.
  const marketEnabled = ref(readCachedBool('market_enabled_cached', false))

  async function fetchCryptoPayConfigured(): Promise<void> {
    try {
      const settings = await adminAPI.cryptoPay.getSettings()
      cryptoPayConfigured.value = settings?.feature_configured === true
      writeCachedBool('crypto_pay_configured_cached', cryptoPayConfigured.value)
    } catch (err) {
      // Keep the cached value on a transient failure.
      console.error('[adminSettings] Failed to fetch crypto pay settings:', err)
    }
  }

  let inFlight: Promise<void> | null = null
  let queuedForce: Promise<void> | null = null

  /**
   * Loads the cached admin settings. A plain call never duplicates a running request; a forced call (after a
   * settings write) waits for a running request and then fetches once more, so it never returns stale values
   * (queued forced calls share that one extra request).
   */
  async function fetch(force = false): Promise<void> {
    if (loaded.value && !force) return
    if (inFlight) {
      if (!force) return
      if (!queuedForce) {
        queuedForce = inFlight.then(() => {
          queuedForce = null
          return startFetch()
        })
      }
      return queuedForce
    }
    return startFetch()
  }

  function startFetch(): Promise<void> {
    const request = load().finally(() => {
      if (inFlight === request) inFlight = null
    })
    inFlight = request
    return request
  }

  async function load(): Promise<void> {
    loading.value = true
    const cryptoPay = fetchCryptoPayConfigured()
    try {
      const settings = await adminAPI.settings.getSettings()
      opsMonitoringEnabled.value = settings.ops_monitoring_enabled ?? true
      writeCachedBool('ops_monitoring_enabled_cached', opsMonitoringEnabled.value)

      opsRealtimeMonitoringEnabled.value = settings.ops_realtime_monitoring_enabled ?? true
      writeCachedBool('ops_realtime_monitoring_enabled_cached', opsRealtimeMonitoringEnabled.value)

      opsQueryModeDefault.value = settings.ops_query_mode_default || 'auto'
      writeCachedString('ops_query_mode_default_cached', opsQueryModeDefault.value)

      customMenuItems.value = Array.isArray(settings.custom_menu_items) ? settings.custom_menu_items : []

      hostedSelfOnboardEnabled.value = settings.hosted_self_onboard_enabled === true
      writeCachedBool('hosted_self_onboard_enabled_cached', hostedSelfOnboardEnabled.value)

      marketEnabled.value = settings.market_enabled === true
      writeCachedBool('market_enabled_cached', marketEnabled.value)

      loaded.value = true
    } catch (err) {
      // Keep cached/default value: do not "flip" the UI based on a transient fetch failure.
      loaded.value = true
      console.error('[adminSettings] Failed to fetch settings:', err)
    } finally {
      await cryptoPay
      loading.value = false
    }
  }

  function setOpsMonitoringEnabledLocal(value: boolean) {
    opsMonitoringEnabled.value = value
    writeCachedBool('ops_monitoring_enabled_cached', value)
    loaded.value = true
  }

  function setOpsRealtimeMonitoringEnabledLocal(value: boolean) {
    opsRealtimeMonitoringEnabled.value = value
    writeCachedBool('ops_realtime_monitoring_enabled_cached', value)
    loaded.value = true
  }

  function setOpsQueryModeDefaultLocal(value: string) {
    opsQueryModeDefault.value = value || 'auto'
    writeCachedString('ops_query_mode_default_cached', opsQueryModeDefault.value)
    loaded.value = true
  }

  // Keep UI consistent if we learn that ops is disabled via feature-gated 404s.
  // (event is dispatched from the axios interceptor)
  let eventHandlerCleanup: (() => void) | null = null

  function initializeEventListeners() {
    if (eventHandlerCleanup) return

    try {
      const handler = () => {
        setOpsMonitoringEnabledLocal(false)
      }
      window.addEventListener('ops-monitoring-disabled', handler)
      eventHandlerCleanup = () => {
        window.removeEventListener('ops-monitoring-disabled', handler)
      }
    } catch {
      // ignore window access failures (SSR)
    }
  }

  if (typeof window !== 'undefined') {
    initializeEventListeners()
  }

  return {
    loaded,
    loading,
    opsMonitoringEnabled,
    opsRealtimeMonitoringEnabled,
    opsQueryModeDefault,
    customMenuItems,
    cryptoPayConfigured,
    hostedSelfOnboardEnabled,
    marketEnabled,
    fetch,
    setOpsMonitoringEnabledLocal,
    setOpsRealtimeMonitoringEnabledLocal,
    setOpsQueryModeDefaultLocal
  }
})
