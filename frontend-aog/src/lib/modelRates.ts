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
  /** The multiple without the sign, e.g. "2.5" (at most 2 decimals). */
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

/** 2.5 → "2.5", 1.25 → "1.25", 3 → "3" (trailing zeros trimmed, at most 2 decimals). */
export function modelRateNum(rate: number): string {
  return String(Number(rate.toFixed(2)))
}

/**
 * The multiples worth telling a buyer, sorted by label. Rates of exactly 1, ≤ 0 or not a finite number
 * are left out. An absent map (an older server) also yields [] — unknown is said as nothing, never as 1×.
 */
export function modelRateItems(map: Record<string, unknown> | null | undefined): ModelRateItem[] {
  if (!map || typeof map !== 'object') return []
  const out: ModelRateItem[] = []
  for (const [pattern, raw] of Object.entries(map)) {
    if (typeof raw !== 'number' || !Number.isFinite(raw) || raw <= 0 || raw === 1) continue
    const num = modelRateNum(raw)
    out.push({ pattern, label: modelRateLabel(pattern), rate: raw, num, text: `${num}×` })
  }
  return out.sort((a, b) => a.label.localeCompare(b.label) || a.pattern.localeCompare(b.pattern))
}

/** The short form used in lists: "Fable 2.5×", several joined with " · "; "" when there is nothing to say. */
export function modelRateShort(map: Record<string, unknown> | null | undefined): string {
  return modelRateItems(map)
    .map((i) => `${i.label} ${i.text}`)
    .join(' · ')
}
