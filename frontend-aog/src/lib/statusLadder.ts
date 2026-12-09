/**
 * What a key's 最高价 can expect right now, read from the public status page's price ladder (GET /api/v1/status,
 * `tiers[].price_steps`). Each step says how many accounts priced at or below it could take a new device:
 * ample (≥ 3), tight (1–2), none, or unknown. Supply only grows with the price, so a cap between two steps that
 * share a known state has that state; otherwise the line falls back to the highest step at or below the cap, and
 * only when that step has room (a cheaper step's "none" is never claimed for a higher cap).
 */
import { onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue'
import { fetchStatus, type PriceStep, type StatusResult, type StepState } from '@/api/status'
import { rateUnits } from './market'

export type KnownStepState = Exclude<StepState, 'unknown'>

export type CapSupply =
  /** The state at this cap. */
  | { kind: 'exact'; state: KnownStepState }
  /** Not known at this cap; the highest step below it has room (`step` = its max_rate). */
  | { kind: 'reference'; step: string; state: 'ample' | 'tight' }
  /** Nothing can be said: "—". */
  | { kind: 'unknown' }

const UNKNOWN: CapSupply = { kind: 'unknown' }

/** What an unknown or unverifiable state shows (a value, not a message: never 没有空号). */
export const NO_DATA = '—'

/** The i18n key of a step state's label, or null for unknown (shown as NO_DATA). */
export function stepStateKey(state: StepState): string | null {
  return state === 'unknown' ? null : `status.ladder.state.${state}`
}

/**
 * The supply at `cap` (a valid 最高价 string, or null when the field is empty or invalid) on a plan's ladder.
 * A cap below the lowest step (or no ladder) is unknown; a cap at or above the highest step reads that step
 * (no owner price can be above it).
 */
export function capSupply(steps: PriceStep[] | undefined, cap: string | null): CapSupply {
  const c = rateUnits(cap)
  if (!steps || steps.length === 0 || c === null || c <= 0) return UNKNOWN
  const units = steps.map((s) => rateUnits(s.max_rate))
  if (units.some((u) => u === null)) return UNKNOWN
  const u = units as number[]
  // The highest step at or below the cap.
  let i = -1
  for (let k = 0; k < u.length; k++) if (u[k] <= c) i = k
  if (i < 0) return UNKNOWN
  const here = steps[i].state
  const exact = u[i] === c || i === u.length - 1
  if (exact) return here === 'unknown' ? UNKNOWN : { kind: 'exact', state: here }
  const next = steps[i + 1].state
  // Between two steps of the same known state: monotone supply pins it.
  if (here !== 'unknown' && here === next) return { kind: 'exact', state: here }
  if (here === 'ample' || here === 'tight') return { kind: 'reference', step: steps[i].max_rate, state: here }
  return UNKNOWN
}

/** A sample older than this is never shown as current (the status page's own limit). */
export const LADDER_STALE_AFTER_MS = 5 * 60_000

export type PlanSupply = { kind: 'maintenance' } | CapSupply

/**
 * The line for one plan (matched by group id, never by name) from a status read: maintenance wording during
 * maintenance; "—" for a disabled page, a failed or stale read, a plan the page does not list or without a ladder.
 */
export function planSupply(res: StatusResult | null, groupId: number | null, cap: string | null, now: number): PlanSupply {
  if (!res || res.kind !== 'ok' || groupId === null) return UNKNOWN
  const data = res.data
  if (data.maintenance.active) return { kind: 'maintenance' }
  const at = Date.parse(data.generated_at)
  if (!Number.isFinite(at) || now - at > LADDER_STALE_AFTER_MS) return UNKNOWN
  const tier = data.tiers.find((t) => t.id === groupId)
  return capSupply(tier?.price_steps, cap)
}

/** How long one read is used before it is read again (the status page's own refresh period). */
export const LADDER_REFRESH_MS = 60_000
const CLOCK_MS = 30_000

/**
 * The anonymous status read behind the key form's line (the same credential-less fetchStatus() as the status
 * page, so a signed-in user sees what a visitor sees). It reads once `wanted()` first turns true (the form
 * offers a free-price plan), then again each time the answer has been used for LADDER_REFRESH_MS (a hidden tab
 * waits until it is shown). Typing and changing plan never read: the caller recomputes from `result`. An older
 * read that answers after a newer one was started is dropped. A failed read never blocks anything: it only
 * turns the line into "—".
 */
export function useStatusRead(wanted: () => boolean): { result: Ref<StatusResult | null>; now: Ref<number> } {
  const result = ref<StatusResult | null>(null)
  const now = ref(Date.now())
  let seq = 0
  let started = false
  let alive = true
  let due = false
  let timer: number | undefined
  let clock: number | undefined

  const visible = () => typeof document === 'undefined' || document.visibilityState !== 'hidden'

  async function load(): Promise<void> {
    const mine = ++seq
    due = false
    window.clearTimeout(timer)
    const res = await fetchStatus()
    if (!alive || mine !== seq) return
    now.value = Date.now()
    result.value = res
    timer = window.setTimeout(() => {
      if (visible()) void load()
      else due = true
    }, LADDER_REFRESH_MS)
  }

  function onVisibility(): void {
    if (!visible()) return
    now.value = Date.now()
    if (due) void load()
  }

  function start(): void {
    if (started || !alive || !wanted()) return
    started = true
    void load()
    clock = window.setInterval(() => {
      if (visible()) now.value = Date.now()
    }, CLOCK_MS)
    document.addEventListener('visibilitychange', onVisibility)
  }

  onMounted(start)
  // Plans that arrive after the form opened can make the read wanted.
  watch(wanted, start)
  onBeforeUnmount(() => {
    alive = false
    seq++
    window.clearTimeout(timer)
    window.clearInterval(clock)
    document.removeEventListener('visibilitychange', onVisibility)
  })
  return { result, now }
}
