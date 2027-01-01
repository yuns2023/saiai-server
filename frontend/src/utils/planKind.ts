/**
 * Owner-declared real subscription plan of a hosted account (a label: upstream
 * credentials cannot prove it, buyers never see it). Selling uses the market
 * plan slug (backend service.MarketPlanForKind):
 * - Claude: Pro / Team Standard → `pro`, Max / Team Premium → `max`, Ultra → `ultra`
 * - OpenAI / Codex: `codex_plus`, `codex_pro`, `codex_team` (1:1)
 * - Antigravity: `agy_standard`, `agy_pro`, `agy_ultra` (1:1)
 * - Grok: `grok_pro`, `grok_heavy` (1:1)
 */
export const PLAN_KINDS = ['pro', 'team_standard', 'max', 'team_premium', 'ultra'] as const
export type PlanKind = (typeof PLAN_KINDS)[number]

export const ALL_PLAN_KINDS = [
  'pro',
  'team_standard',
  'max',
  'team_premium',
  'ultra',
  'codex_plus',
  'codex_pro',
  'codex_team',
  'agy_standard',
  'agy_pro',
  'agy_ultra',
  'grok_pro',
  'grok_heavy'
] as const
export type AnyPlanKind = (typeof ALL_PLAN_KINDS)[number]

const NAMES = new Map<string, string>([
  ['pro', 'Pro'],
  ['team_standard', 'Team Standard'],
  ['max', 'Max'],
  ['team_premium', 'Team Premium'],
  ['ultra', 'Ultra'],
  ['codex_plus', 'Codex Plus'],
  ['codex_pro', 'Codex Pro'],
  ['codex_team', 'Codex Team'],
  ['agy_standard', 'Antigravity Standard'],
  ['agy_pro', 'Antigravity Pro'],
  ['agy_ultra', 'Antigravity Ultra'],
  ['grok_pro', 'Grok Pro'],
  ['grok_heavy', 'Grok Heavy']
])

export const PLAN_KINDS_BY_PLATFORM: Readonly<Record<string, readonly AnyPlanKind[]>> = {
  anthropic: PLAN_KINDS,
  openai: ['codex_plus', 'codex_pro', 'codex_team'],
  antigravity: ['agy_standard', 'agy_pro', 'agy_ultra'],
  grok: ['grok_pro', 'grok_heavy']
}

/** Allowed owner-declared plan kinds for a platform; empty for unsupported platforms. */
export function planKindsForPlatform(platform: string | null | undefined): readonly AnyPlanKind[] {
  if (!platform || !Object.prototype.hasOwnProperty.call(PLAN_KINDS_BY_PLATFORM, platform)) return []
  return PLAN_KINDS_BY_PLATFORM[platform]
}

export function supportsPlanKindPlatform(platform: string | null | undefined): boolean {
  return planKindsForPlatform(platform).length > 0
}

/** Effective stored plan kind on an account row (prefers hosted_plan_kind, falls back to claude_plan_kind). */
export function accountPlanKind(
  account: { hosted_plan_kind?: string | null; claude_plan_kind?: string | null } | null | undefined
): string | null {
  return account?.hosted_plan_kind ?? account?.claude_plan_kind ?? null
}

/** "Team Standard" / "Codex Plus"; '' when absent or unknown (callers show 未标注). */
export function planKindName(kind: string | null | undefined): string {
  return (typeof kind === 'string' && NAMES.get(kind)) || ''
}

export function isPlanKind(v: unknown): v is PlanKind {
  return typeof v === 'string' && (PLAN_KINDS as readonly string[]).includes(v)
}

/** The market plan slug a kind sells under; '' for an unknown kind. */
export function marketPlanForKind(kind: string | null | undefined): string {
  switch (kind) {
    case 'pro':
    case 'team_standard':
      return 'pro'
    case 'max':
    case 'team_premium':
      return 'max'
    case 'ultra':
      return 'ultra'
    case 'codex_plus':
    case 'codex_pro':
    case 'codex_team':
    case 'agy_standard':
    case 'agy_pro':
    case 'agy_ultra':
    case 'grok_pro':
    case 'grok_heavy':
      return kind
    default:
      return ''
  }
}

/** The kind's plan differs from the listing's plan (both known). */
export function kindPlanMismatch(kind: string | null | undefined, listingPlan: string | null | undefined): boolean {
  const want = marketPlanForKind(kind)
  return !!want && !!listingPlan && want !== listingPlan
}
