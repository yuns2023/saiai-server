import { getAntigravitySwitches } from '@/api/admin/settings'
import { antigravityPlatformEnabled } from '@/utils/platforms'

/**
 * Loads the server's antigravity switches into `antigravityPlatformEnabled`
 * (admin pages only). Any failure, a missing field or a non-boolean value means
 * off; the previous value is cleared when a load starts and never kept.
 */
export async function loadAntigravityPlatformSwitch(): Promise<boolean> {
  // Unknown while loading: never keep a stale "on" from an earlier page visit.
  antigravityPlatformEnabled.value = false
  try {
    const switches = await getAntigravitySwitches()
    antigravityPlatformEnabled.value = switches.effective.platform_enabled === true
  } catch {
    antigravityPlatformEnabled.value = false
  }
  return antigravityPlatformEnabled.value
}
