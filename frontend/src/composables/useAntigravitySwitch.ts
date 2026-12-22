import { getAntigravitySwitches } from '@/api/admin/settings'
import { antigravityPlatformEnabled } from '@/utils/platforms'

let switchOpSeq = 0
let activeWrites = 0
let writeBarrier: Promise<void> | null = null
let releaseWriteBarrier: (() => void) | null = null

async function waitForPendingWrites(): Promise<void> {
  while (writeBarrier !== null) {
    await writeBarrier
  }
}

/**
 * Acquires a new generation token for a switch read or write operation.
 * Only the latest token may commit to `antigravityPlatformEnabled`.
 */
export function beginAntigravitySwitchOp(): number {
  return ++switchOpSeq
}

/**
 * Commits an effective `platform_enabled` boolean only if `opSeq` is still the
 * latest operation. Returns whether the commit was applied.
 */
export function commitAntigravitySwitchOp(opSeq: number, enabled: boolean): boolean {
  if (opSeq !== switchOpSeq) return false
  antigravityPlatformEnabled.value = enabled === true
  return true
}

/**
 * Starts a cross-consumer write barrier so concurrent GETs from other pages/cards
 * wait for the in-flight PUT to finish before reading back state.
 */
export function beginAntigravitySwitchWrite(): { opSeq: number; finish: () => void } {
  const opSeq = ++switchOpSeq
  if (activeWrites === 0) {
    writeBarrier = new Promise<void>((resolve) => {
      releaseWriteBarrier = resolve
    })
  }
  activeWrites += 1
  let finished = false
  const finish = () => {
    if (finished) return
    finished = true
    activeWrites -= 1
    if (activeWrites === 0) {
      const release = releaseWriteBarrier
      writeBarrier = null
      releaseWriteBarrier = null
      release?.()
    }
  }
  return { opSeq, finish }
}

/**
 * Immediately marks the Antigravity platform switch disabled (e.g. when the
 * server refuses a write with `PLATFORM_RETIRED`) and invalidates older ops.
 */
export function forceAntigravityPlatformDisabled(): void {
  switchOpSeq += 1
  antigravityPlatformEnabled.value = false
}

/**
 * Page-mount fail-closed loader for `antigravityPlatformEnabled`.
 * Clears any stale "on" immediately while loading, waits for any in-flight
 * write barrier, and applies strictly parsed `effective.platform_enabled`.
 */
export async function loadAntigravityPlatformSwitch(signal?: AbortSignal): Promise<boolean> {
  // Unknown while loading: never keep a stale "on" from an earlier page visit.
  antigravityPlatformEnabled.value = false
  if (writeBarrier !== null) {
    await waitForPendingWrites()
  }
  const seq = beginAntigravitySwitchOp()
  if (signal?.aborted) {
    return antigravityPlatformEnabled.value
  }
  try {
    const switches = await getAntigravitySwitches()
    if (!signal?.aborted) {
      commitAntigravitySwitchOp(seq, switches.effective.platform_enabled === true)
    }
  } catch {
    if (!signal?.aborted) {
      commitAntigravitySwitchOp(seq, false)
    }
  }
  return antigravityPlatformEnabled.value
}

/**
 * Background refresh loader for `antigravityPlatformEnabled` (used on manual
 * list refresh and post-error reconciliation). Unlike the mount loader, it does
 * NOT eagerly flip `antigravityPlatformEnabled` to false while the GET is in
 * flight, so active selections/dialogs/filters remain intact when the switch is
 * still ON. Commits false only if the GET confirms off, fails, or is incomplete.
 */
export async function refreshAntigravityPlatformSwitch(signal?: AbortSignal): Promise<boolean> {
  if (writeBarrier !== null) {
    await waitForPendingWrites()
  }
  const seq = beginAntigravitySwitchOp()
  if (signal?.aborted) {
    return antigravityPlatformEnabled.value
  }
  try {
    const switches = await getAntigravitySwitches()
    if (!signal?.aborted) {
      commitAntigravitySwitchOp(seq, switches.effective.platform_enabled === true)
    }
  } catch {
    if (!signal?.aborted) {
      commitAntigravitySwitchOp(seq, false)
    }
  }
  return antigravityPlatformEnabled.value
}
