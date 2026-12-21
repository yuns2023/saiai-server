import { getAntigravitySwitches } from '@/api/admin/settings'
import { antigravityPlatformEnabled } from '@/utils/platforms'

let loadSeq = 0

/**
 * Loads the server's antigravity switches into `antigravityPlatformEnabled`
 * (admin pages only). Any failure, a missing field or a non-boolean value means
 * off; the previous value is cleared when a load starts and never kept.
 * Out-of-order or aborted loads never overwrite the current state.
 */
export async function loadAntigravityPlatformSwitch(signal?: AbortSignal): Promise<boolean> {
  const seq = ++loadSeq
  // Unknown while loading: never keep a stale "on" from an earlier page visit.
  antigravityPlatformEnabled.value = false
  if (signal?.aborted) {
    return antigravityPlatformEnabled.value
  }
  try {
    const switches = await getAntigravitySwitches()
    if (seq === loadSeq && !signal?.aborted) {
      antigravityPlatformEnabled.value = switches.effective.platform_enabled === true
    }
  } catch {
    if (seq === loadSeq && !signal?.aborted) {
      antigravityPlatformEnabled.value = false
    }
  }
  return antigravityPlatformEnabled.value
}
