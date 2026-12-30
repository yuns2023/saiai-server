/**
 * Application State Store
 * Manages global UI state including sidebar, loading indicators, and toast notifications
 */

import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import type { Toast, ToastType, PublicSettings } from '@/types'
import { getPublicSettings as fetchPublicSettingsAPI } from '@/api/auth'
import {
  antigravityUserVisibleEnabled as antigravityUserVisibleEnabledRef,
  grokUserVisibleEnabled as grokUserVisibleEnabledRef
} from '@/utils/platforms'

export const useAppStore = defineStore('app', () => {
  // ==================== State ====================

  const sidebarCollapsed = ref<boolean>(false)
  const mobileOpen = ref<boolean>(false)
  const loading = ref<boolean>(false)
  const toasts = ref<Toast[]>([])

  // Public settings cache state
  const publicSettingsLoaded = ref<boolean>(false)
  const publicSettingsLoading = ref<boolean>(false)
  const siteName = ref<string>('SAiAi')
  const siteLogo = ref<string>('')
  const siteVersion = ref<string>('')
  const contactInfo = ref<string>('')
  const apiBaseUrl = ref<string>('')
  const docUrl = ref<string>('')
  const cachedPublicSettings = ref<PublicSettings | null>(null)

  // Auto-incrementing ID for toasts
  let toastIdCounter = 0

  // ==================== Computed ====================

  const hasActiveToasts = computed(() => toasts.value.length > 0)
  const backendModeEnabled = computed(() => cachedPublicSettings.value?.backend_mode_enabled ?? false)

  const loadingCount = ref<number>(0)

  // ==================== Actions ====================

  /**
   * Toggle sidebar collapsed state
   */
  function toggleSidebar(): void {
    sidebarCollapsed.value = !sidebarCollapsed.value
  }

  /**
   * Set sidebar collapsed state explicitly
   * @param collapsed - Whether sidebar should be collapsed
   */
  function setSidebarCollapsed(collapsed: boolean): void {
    sidebarCollapsed.value = collapsed
  }

  /**
   * Toggle mobile sidebar open state
   */
  function toggleMobileSidebar(): void {
    mobileOpen.value = !mobileOpen.value
  }

  /**
   * Set mobile sidebar open state explicitly
   * @param open - Whether mobile sidebar should be open
   */
  function setMobileOpen(open: boolean): void {
    mobileOpen.value = open
  }

  /**
   * Set global loading state
   * @param isLoading - Whether app is in loading state
   */
  function setLoading(isLoading: boolean): void {
    if (isLoading) {
      loadingCount.value++
    } else {
      loadingCount.value = Math.max(0, loadingCount.value - 1)
    }
    loading.value = loadingCount.value > 0
  }

  /**
   * Show a toast notification
   * @param type - Type of toast (success, error, info, warning)
   * @param message - Toast message content
   * @param duration - Auto-dismiss duration in ms (undefined = no auto-dismiss)
   * @returns Toast ID for manual dismissal
   */
  function showToast(type: ToastType, message: string, duration?: number): string {
    const id = `toast-${++toastIdCounter}`
    const toast: Toast = {
      id,
      type,
      message,
      duration,
      startTime: duration !== undefined ? Date.now() : undefined
    }

    toasts.value.push(toast)

    // Auto-dismiss if duration is specified
    if (duration !== undefined) {
      setTimeout(() => {
        hideToast(id)
      }, duration)
    }

    return id
  }

  /**
   * Show a success toast
   * @param message - Success message
   * @param duration - Auto-dismiss duration in ms (default: 3000)
   */
  function showSuccess(message: string, duration: number = 3000): string {
    return showToast('success', message, duration)
  }

  /**
   * Show an error toast
   * @param message - Error message
   * @param duration - Auto-dismiss duration in ms (default: 5000)
   */
  function showError(message: string, duration: number = 5000): string {
    return showToast('error', message, duration)
  }

  /**
   * Show an info toast
   * @param message - Info message
   * @param duration - Auto-dismiss duration in ms (default: 3000)
   */
  function showInfo(message: string, duration: number = 3000): string {
    return showToast('info', message, duration)
  }

  /**
   * Show a warning toast
   * @param message - Warning message
   * @param duration - Auto-dismiss duration in ms (default: 4000)
   */
  function showWarning(message: string, duration: number = 4000): string {
    return showToast('warning', message, duration)
  }

  /**
   * Hide a specific toast by ID
   * @param id - Toast ID to hide
   */
  function hideToast(id: string): void {
    const index = toasts.value.findIndex((t) => t.id === id)
    if (index !== -1) {
      toasts.value.splice(index, 1)
    }
  }

  /**
   * Clear all toasts
   */
  function clearAllToasts(): void {
    toasts.value = []
  }

  /**
   * Execute an async operation with loading state
   * Automatically manages loading indicator
   * @param operation - Async operation to execute
   * @returns Promise resolving to operation result
   */
  async function withLoading<T>(operation: () => Promise<T>): Promise<T> {
    setLoading(true)
    try {
      return await operation()
    } finally {
      setLoading(false)
    }
  }

  /**
   * Execute an async operation with loading and error handling
   * Shows error toast on failure
   * @param operation - Async operation to execute
   * @param errorMessage - Custom error message (optional)
   * @returns Promise resolving to operation result or null on error
   */
  async function withLoadingAndError<T>(
    operation: () => Promise<T>,
    errorMessage?: string
  ): Promise<T | null> {
    setLoading(true)
    try {
      return await operation()
    } catch (error) {
      const message = errorMessage || (error as { message?: string }).message || 'An error occurred'
      showError(message)
      return null
    } finally {
      setLoading(false)
    }
  }

  /**
   * Reset app state to defaults
   * Useful for cleanup or testing
   */
  function reset(): void {
    sidebarCollapsed.value = false
    loading.value = false
    loadingCount.value = 0
    toasts.value = []
  }

  // ==================== Public Settings Management ====================

  const antigravityUserVisibleEnabled = computed(() => antigravityUserVisibleEnabledRef.value === true)
  const grokUserVisibleEnabled = computed(() => grokUserVisibleEnabledRef.value === true)

  /**
   * Apply settings to store state (internal helper to avoid code duplication)
   */
  function applySettings(config: PublicSettings): void {
    cachedPublicSettings.value = config
    antigravityUserVisibleEnabledRef.value = config.antigravity_user_visible_enabled === true
    grokUserVisibleEnabledRef.value = config.grok_user_visible_enabled === true
    siteName.value = config.site_name || 'SAiAi'
    siteLogo.value = config.site_logo || ''
    siteVersion.value = config.version || ''
    contactInfo.value = config.contact_info || ''
    apiBaseUrl.value = config.api_base_url || ''
    docUrl.value = config.doc_url || ''
    publicSettingsLoaded.value = true
  }

  /**
   * Authoritative mutator for public Antigravity user visibility.
   * Advances `publicSettingsOpSeq` so an older in-flight fetch cannot revert it.
   */
  function setAntigravityUserVisible(enabled: boolean): void {
    publicSettingsOpSeq += 1
    const next = enabled === true
    antigravityUserVisibleEnabledRef.value = next
    if (cachedPublicSettings.value) {
      cachedPublicSettings.value = {
        ...cachedPublicSettings.value,
        antigravity_user_visible_enabled: next
      }
    }
  }

  function setGrokUserVisible(enabled: boolean): void {
    publicSettingsOpSeq += 1
    const next = enabled === true
    grokUserVisibleEnabledRef.value = next
    if (cachedPublicSettings.value) {
      cachedPublicSettings.value = {
        ...cachedPublicSettings.value,
        grok_user_visible_enabled: next
      }
    }
  }

  /**
   * Fetch public settings (uses cache unless force=true)
   * @param force - Force refresh from API
   */
  async function fetchPublicSettings(force = false): Promise<PublicSettings | null> {
    // Check for injected config from server (only once during initialization; never after clear)
    if (!publicSettingsLoaded.value && !force && !injectedConfigDisabled && window.__APP_CONFIG__) {
      injectedConfigDisabled = true
      applySettings(window.__APP_CONFIG__)
      return window.__APP_CONFIG__
    }

    // Return cached data if available and not forcing refresh
    if (publicSettingsLoaded.value && !force) {
      if (cachedPublicSettings.value) {
        return { ...cachedPublicSettings.value }
      }
      return {
        registration_enabled: false,
        email_verify_enabled: false,
        registration_email_suffix_whitelist: [],
        promo_code_enabled: true,
        password_reset_enabled: false,
        invitation_code_enabled: false,
        invitation_code_hint: '',
        turnstile_enabled: false,
        turnstile_site_key: '',
        site_name: siteName.value,
        site_logo: siteLogo.value,
        site_subtitle: '',
        api_base_url: apiBaseUrl.value,
        api_endpoints: [],
        contact_info: contactInfo.value,
        doc_url: docUrl.value,
        home_content: '',
        hide_ccs_import_button: false,
        purchase_subscription_enabled: false,
        purchase_subscription_url: '',
        custom_menu_items: [],
        linuxdo_oauth_enabled: false,
        backend_mode_enabled: false,
        maintenance_mode_enabled: false,
        maintenance_message: '',
        version: siteVersion.value
      }
    }

    // A request is already running. A plain call does not duplicate it; a forced one (e.g. after a settings
    // save) must see the newer values, so it waits for that request and then fetches once more (queued forced
    // calls share that one extra request).
    if (publicSettingsInFlight) {
      if (!force) return null
      if (!publicSettingsQueuedForce) {
        const queuedEpoch = cacheClearEpoch
        publicSettingsQueuedForce = publicSettingsInFlight.then(() => {
          publicSettingsQueuedForce = null
          if (queuedEpoch !== cacheClearEpoch) return null
          return startPublicSettingsFetch(true)
        })
      }
      return publicSettingsQueuedForce
    }
    return startPublicSettingsFetch(force)
  }

  let publicSettingsOpSeq = 0
  let cacheClearEpoch = 0
  let injectedConfigDisabled = false
  let publicSettingsInFlight: Promise<PublicSettings | null> | null = null
  let publicSettingsQueuedForce: Promise<PublicSettings | null> | null = null

  function startPublicSettingsFetch(force = false): Promise<PublicSettings | null> {
    const seq = ++publicSettingsOpSeq
    const startEpoch = cacheClearEpoch
    const request = (async () => {
      publicSettingsLoading.value = true
      try {
        const data = await fetchPublicSettingsAPI()
        if (seq !== publicSettingsOpSeq || startEpoch !== cacheClearEpoch) {
          return null
        }
        applySettings(data)
        return data
      } catch (error) {
        console.error('Failed to fetch public settings:', error)
        if (force && seq === publicSettingsOpSeq && startEpoch === cacheClearEpoch) {
          setAntigravityUserVisible(false)
        }
        return null
      } finally {
        publicSettingsLoading.value = false
      }
    })().finally(() => {
      if (publicSettingsInFlight === request) publicSettingsInFlight = null
    })
    publicSettingsInFlight = request
    return request
  }

  /**
   * Clear public settings cache
   */
  function clearPublicSettingsCache(): void {
    cacheClearEpoch += 1
    publicSettingsOpSeq += 1
    injectedConfigDisabled = true
    publicSettingsLoaded.value = false
    cachedPublicSettings.value = null
    antigravityUserVisibleEnabledRef.value = false
    grokUserVisibleEnabledRef.value = false
  }

  /**
   * Initialize settings from injected config (window.__APP_CONFIG__)
   * This is called synchronously before Vue app mounts to prevent flash
   * @returns true if config was found and applied, false otherwise
   */
  function initFromInjectedConfig(): boolean {
    if (window.__APP_CONFIG__) {
      injectedConfigDisabled = true
      applySettings(window.__APP_CONFIG__)
      return true
    }
    return false
  }

  // ==================== Return Store API ====================

  return {
    // State
    sidebarCollapsed,
    mobileOpen,
    loading,
    toasts,

    // Public settings state
    publicSettingsLoaded,
    siteName,
    siteLogo,
    siteVersion,
    contactInfo,
    apiBaseUrl,
    docUrl,
    cachedPublicSettings,

    // Computed
    hasActiveToasts,
    backendModeEnabled,
    antigravityUserVisibleEnabled,
    grokUserVisibleEnabled,

    // Actions
    toggleSidebar,
    setSidebarCollapsed,
    toggleMobileSidebar,
    setMobileOpen,
    setLoading,
    showToast,
    showSuccess,
    showError,
    showInfo,
    showWarning,
    hideToast,
    clearAllToasts,
    withLoading,
    withLoadingAndError,
    reset,

    // Public settings actions
    fetchPublicSettings,
    clearPublicSettingsCache,
    initFromInjectedConfig,
    setAntigravityUserVisible,
    setGrokUserVisible
  }
})
