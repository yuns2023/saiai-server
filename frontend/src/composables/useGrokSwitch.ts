import { getGrokSwitches } from '@/api/admin/settings'
import { invalidateAllGrokUsage } from '@/utils/accountUsageCache'
import { grokPlatformEnabled } from '@/utils/platforms'

let switchOpSeq = 0
let activeWrites = 0
let writeBarrier: Promise<void> | null = null
let releaseWriteBarrier: (() => void) | null = null

export async function waitForPendingGrokSwitchWrites(): Promise<void> {
  while (writeBarrier !== null) {
    await writeBarrier
  }
}

export function isCurrentGrokSwitchOp(opSeq: number): boolean {
  return opSeq === switchOpSeq
}

export function beginGrokSwitchOp(): number {
  return ++switchOpSeq
}

function setPlatformEnabled(next: boolean): void {
  const prev = grokPlatformEnabled.value
  grokPlatformEnabled.value = next
  if (prev && !next) {
    invalidateAllGrokUsage()
  }
}

export function commitGrokSwitchOp(opSeq: number, enabled: boolean): boolean {
  if (opSeq !== switchOpSeq) return false
  setPlatformEnabled(enabled === true)
  return true
}

export function beginGrokSwitchWrite(): { opSeq: number; finish: () => void } {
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

export function forceGrokPlatformDisabled(): void {
  switchOpSeq += 1
  setPlatformEnabled(false)
}

/**
 * Page-mount fail-closed loader for `grokPlatformEnabled`.
 */
export async function loadGrokPlatformSwitch(signal?: AbortSignal): Promise<boolean> {
  setPlatformEnabled(false)
  if (writeBarrier !== null) {
    await waitForPendingGrokSwitchWrites()
  }
  const seq = beginGrokSwitchOp()
  if (signal?.aborted) {
    return grokPlatformEnabled.value
  }
  try {
    const switches = await getGrokSwitches()
    if (!signal?.aborted) {
      commitGrokSwitchOp(seq, switches.effective.platform_enabled === true)
    }
  } catch {
    if (!signal?.aborted) {
      commitGrokSwitchOp(seq, false)
    }
  }
  return grokPlatformEnabled.value
}

/**
 * Background refresh loader for `grokPlatformEnabled` (preserves active state
 * while GET is in flight).
 */
export async function refreshGrokPlatformSwitch(signal?: AbortSignal): Promise<boolean> {
  if (writeBarrier !== null) {
    await waitForPendingGrokSwitchWrites()
  }
  const seq = beginGrokSwitchOp()
  if (signal?.aborted) {
    return grokPlatformEnabled.value
  }
  try {
    const switches = await getGrokSwitches()
    if (!signal?.aborted) {
      commitGrokSwitchOp(seq, switches.effective.platform_enabled === true)
    }
  } catch {
    if (!signal?.aborted) {
      commitGrokSwitchOp(seq, false)
    }
  }
  return grokPlatformEnabled.value
}
