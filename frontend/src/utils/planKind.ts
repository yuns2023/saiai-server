/**
 * Owner-declared real Claude plan of a hosted account (a label: a setup-token
 * cannot prove it, buyers never see it). Selling uses the market plan slug:
 * Pro and Team Standard sell as `pro`, Max and Team Premium as `max`, Ultra as
 * `ultra` (backend service.MarketPlanForKind).
 */
export const PLAN_KINDS = ['pro', 'team_standard', 'max', 'team_premium', 'ultra'] as const
export type PlanKind = (typeof PLAN_KINDS)[number]

const NAMES: Record<string, string> = { pro: 'Pro', team_standard: 'Team Standard', max: 'Max', team_premium: 'Team Premium', ultra: 'Ultra' }

/** "Team Standard"; '' when absent or unknown (callers show 未标注). */
export function planKindName(kind: string | null | undefined): string {
  return (kind && NAMES[kind]) || ''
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
    default:
      return ''
  }
}

/** The kind's plan differs from the listing's plan (both known). */
export function kindPlanMismatch(kind: string | null | undefined, listingPlan: string | null | undefined): boolean {
  const want = marketPlanForKind(kind)
  return !!want && !!listingPlan && want !== listingPlan
}
