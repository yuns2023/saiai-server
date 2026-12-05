/**
 * Per-model rate multiples of a plan (group.model_rate_multipliers), as buyers read them:
 * {"claude-fable-*": 2.5} → "Fable 2.5×". Built from the configuration only, never from a fixed model list.
 */

export interface ModelRateItem {
  /** The configured key, e.g. "claude-fable-*". */
  pattern: string
  /** "Fable" for claude-<name>-*; the raw pattern for anything else. */
  label: string
  rate: number
  /** The multiple without the sign, e.g. "2.5" (at most 4 decimals). */
  num: string
  /** The multiple as shown, e.g. "2.5×". */
  text: string
}

const FAMILY = /^claude-([a-z0-9]+)-\*$/i

/** "claude-fable-*" → "Fable"; a pattern of another shape is shown as written. */
export function modelRateLabel(pattern: string): string {
  const m = FAMILY.exec(pattern.trim())
  if (!m) return pattern
  const name = m[1]
  return name.charAt(0).toUpperCase() + name.slice(1).toLowerCase()
}

/** 2.5 → "2.5", 1.004 → "1.004", 0.0001 → "0.0001", 3 → "3" (the server keeps at most 4 decimals; trailing zeros trimmed). */
export function modelRateNum(rate: number): string {
  return String(Number(rate.toFixed(4)))
}

/**
 * The multiples worth telling a buyer, sorted by label. Negative, non-finite and non-number rates are left out;
 * 0 (a free model) is shown. A rate of exactly 1 is shown only next to another rule (it is then an exception,
 * e.g. claude-fable-* 2.5 with claude-fable-mini 1); alone it changes nothing and is not mentioned. An absent
 * map (an older server) also yields [] — unknown is said as nothing, never as 1×.
 */
export function modelRateItems(map: Record<string, unknown> | null | undefined): ModelRateItem[] {
  if (!map || typeof map !== 'object') return []
  const valid = Object.entries(map).filter((e): e is [string, number] => typeof e[1] === 'number' && Number.isFinite(e[1]) && e[1] >= 0)
  if (!valid.some(([, r]) => r !== 1)) return []
  return valid
    .map(([pattern, rate]) => {
      const num = modelRateNum(rate)
      return { pattern, label: modelRateLabel(pattern), rate, num, text: `${num}×` }
    })
    .sort((a, b) => a.label.localeCompare(b.label) || a.pattern.localeCompare(b.pattern))
}

/** The short form used in lists: "Fable 2.5×", several joined with " · "; "" when there is nothing to say. */
export function modelRateShort(map: Record<string, unknown> | null | undefined): string {
  return modelRateItems(map)
    .map((i) => `${i.label} ${i.text}`)
    .join(' · ')
}
