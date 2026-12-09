/**
 * What a key's 最高价 can expect right now, read from the public status page's price ladder (GET /api/v1/status,
 * `tiers[].price_steps`). Each step says how many accounts priced at or below it could take a new device:
 * ample (≥ 3), tight (1–2), none, or unknown. Supply only grows with the price, so a cap between two steps that
 * share a known state has that state; otherwise the line names the highest step at or below the cap as a
 * reference ("按 15% 档参考"), and a cheaper step's "none" is said as that step's, with "a higher max price may
 * find one", never as the cap's own answer.
 */
import { onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue'
import { fetchStatus, type PriceStep, type StatusResult, type StepState } from '@/api/status'
import { rateUnits, type AskRange } from './market'

export type KnownStepState = Exclude<StepState, 'unknown'>

export type CapSupply =
  /** The state at this cap. */
  | { kind: 'exact'; state: KnownStepState }
  /** Not known at this cap: the state of the highest step below it (`step` = its max_rate). */
  | { kind: 'reference'; step: string; state: KnownStepState }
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
  if (here === 'unknown') return UNKNOWN
  return { kind: 'reference', step: steps[i].max_rate, state: here }
}

/** A sample older than this is never shown as current (the status page's own limit). */
export const LADDER_STALE_AFTER_MS = 5 * 60_000

export type PlanSupply = { kind: 'maintenance' } | CapSupply

/** The highest valid ask of a range (min + k·step ≤ max), in 1e-4 units; null when unreadable. */
function highestAsk(range: AskRange): number | null {
  const lo = rateUnits(range.min)
  const hi = rateUnits(range.max)
  const step = rateUnits(range.step)
  if (lo === null || hi === null || step === null || lo <= 0 || step <= 0 || lo > hi) return null
  return lo + Math.floor((hi - lo) / step) * step
}

/** When a held answer stops being shown (client clock): received or sampled LADDER_STALE_AFTER_MS ago. */
export function ladderExpiresAt(res: StatusResult | null, receivedAt: number): number | null {
  if (!res || res.kind !== 'ok') return null
  const at = Date.parse(res.data.generated_at)
  return Math.min(receivedAt, Number.isFinite(at) ? at : -Infinity) + LADDER_STALE_AFTER_MS
}

/**
 * The line for one plan (matched by group id, never by name) from a status read. "—" for: a read not held, failed,
 * received or sampled more than LADDER_STALE_AFTER_MS ago (maintenance included); a disabled page; a plan the
 * page does not list or lists without a ladder; a ladder whose ends are not the price range the form shows
 * (lowest step = range minimum, highest step = highest valid ask: otherwise one side is out of date). The cap is
 * compared with the published steps as typed (never snapped to the form's own grid, which may be the stale one).
 */
export function planSupply(
  res: StatusResult | null,
  groupId: number | null,
  cap: string | null,
  range: AskRange | null,
  now: number,
  receivedAt: number
): PlanSupply {
  const expires = ladderExpiresAt(res, receivedAt)
  if (!res || res.kind !== 'ok' || groupId === null || expires === null || now > expires) return UNKNOWN
  const data = res.data
  if (data.maintenance.active) return { kind: 'maintenance' }
  const steps = data.tiers.find((t) => t.id === groupId)?.price_steps
  if (!steps?.length || !range) return UNKNOWN
  const top = highestAsk(range)
  if (top === null || rateUnits(steps[0].max_rate) !== rateUnits(range.min) || rateUnits(steps[steps.length - 1].max_rate) !== top) return UNKNOWN
  return capSupply(steps, cap)
}

/** How long one read is used before it is read again (the status page's own refresh period). */
export const LADDER_REFRESH_MS = 60_000
const CLOCK_MS = 30_000

/**
 * The anonymous status read behind the key form's line (the same credential-less fetchStatus() as the status
 * page, so a signed-in user sees what a visitor sees). It reads once `wanted()` first turns true (the form
 * offers a free-price plan), then again each time the answer has been used for LADDER_REFRESH_MS (a hidden tab
 * waits until it is shown). Typing and changing plan never read: the caller recomputes from `result`, which
 * only holds an answer received before the current `selection()` (a read still in flight when the plan changes
 * is dropped and the line says "—" until the next regular read). An older read that answers after a newer one
 * was started is dropped. `now` also ticks at the held answer's exact expiry and when the tab is shown again.
 * A failed read never blocks anything: it only turns the line into "—".
 */
export function useStatusRead(
  wanted: () => boolean,
  selection: () => unknown
): { result: Ref<StatusResult | null>; now: Ref<number>; receivedAt: Ref<number> } {
  const result = ref<StatusResult | null>(null)
  const now = ref(Date.now())
  /** When `result` arrived (client clock): an answer held too long is not shown, maintenance included. */
  const receivedAt = ref(0)
  let seq = 0
  let picks = 0
  let started = false
  let alive = true
  let due = false
  let timer: number | undefined
  let expiry: number | undefined
  let clock: number | undefined

  const visible = () => typeof document === 'undefined' || document.visibilityState !== 'hidden'

  function tick(): void {
    now.value = Date.now()
  }

  async function load(): Promise<void> {
    const mine = ++seq
    const pickedAt = picks
    due = false
    window.clearTimeout(timer)
    const res = await fetchStatus()
    if (!alive || mine !== seq) return
    tick()
    receivedAt.value = now.value
    // The plan changed while this read was out: it is not used for the new plan.
    result.value = pickedAt === picks ? res : null
    timer = window.setTimeout(() => {
      if (visible()) void load()
      else due = true
    }, LADDER_REFRESH_MS)
    window.clearTimeout(expiry)
    const end = ladderExpiresAt(result.value, receivedAt.value)
    if (end !== null) expiry = window.setTimeout(tick, Math.max(0, end - Date.now()) + 1)
  }

  function onVisibility(): void {
    if (!visible()) return
    tick()
    if (due) void load()
  }

  function start(): void {
    if (started || !alive || !wanted()) return
    started = true
    void load()
    clock = window.setInterval(() => {
      if (visible()) tick()
    }, CLOCK_MS)
    document.addEventListener('visibilitychange', onVisibility)
  }

  onMounted(start)
  // Plans that arrive after the form opened can make the read wanted.
  watch(wanted, start)
  watch(selection, () => picks++, { flush: 'sync' })
  onBeforeUnmount(() => {
    alive = false
    seq++
    window.clearTimeout(timer)
    window.clearTimeout(expiry)
    window.clearInterval(clock)
    document.removeEventListener('visibilitychange', onVisibility)
  })
  return { result, now, receivedAt }
}
