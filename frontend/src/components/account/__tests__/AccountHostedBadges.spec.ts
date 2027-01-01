import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

import AccountHostedBadges from '../AccountHostedBadges.vue'

describe('AccountHostedBadges', () => {
  it('renders nothing for an ordinary account or an older server', () => {
    expect(mount(AccountHostedBadges, { props: { account: {} } }).html()).not.toContain('badge')
    expect(mount(AccountHostedBadges, { props: { account: { self_onboarded: false, identity_unknown: false, owner_paused_at: null, owner_withdraw_requested_at: null } } }).html()).not.toContain('badge')
  })

  it('shows a badge per set field; owner states come from the timestamps', () => {
    const w = mount(AccountHostedBadges, {
      props: { account: { self_onboarded: true, identity_unknown: true, owner_paused_at: '2026-11-18T03:00:00Z', owner_withdraw_requested_at: '2026-11-18T04:00:00Z' } }
    })
    expect(w.get('[data-testid=account-self-onboarded]').text()).toBe('admin.accounts.selfOnboarded')
    expect(w.get('[data-testid=account-identity-unknown]').text()).toBe('admin.accounts.identityUnknown')
    expect(w.get('[data-testid=account-owner-paused]').text()).toBe('admin.accounts.ownerPaused')
    expect(w.get('[data-testid=account-withdraw-requested]').text()).toBe('admin.accounts.withdrawRequested')
  })

  it('shows the owner-declared kind across hosted platforms; 未标注 for hosted accounts without one', () => {
    const base = { self_onboarded: false, identity_unknown: false, owner_paused_at: null, owner_withdraw_requested_at: null }
    const kind = (account: Record<string, unknown>) => mount(AccountHostedBadges, { props: { account: { ...base, ...account } } }).find('[data-testid=account-plan-kind]')
    expect(kind({ platform: 'anthropic', claude_plan_kind: 'team_standard', owner_user_id: null }).text()).toBe('Team Standard')
    expect(kind({ platform: 'antigravity', hosted_plan_kind: 'agy_ultra', owner_user_id: 1 }).text()).toBe('Antigravity Ultra')
    expect(kind({ platform: 'openai', hosted_plan_kind: 'codex_plus', owner_user_id: 1 }).text()).toBe('Codex Plus')
    expect(kind({ platform: 'grok', hosted_plan_kind: 'grok_heavy', owner_user_id: null }).text()).toBe('Grok Heavy')
    expect(kind({ platform: 'anthropic', claude_plan_kind: null, self_onboarded: true }).text()).toBe('admin.accounts.planKind.unknown')
    expect(kind({ platform: 'anthropic', claude_plan_kind: null, owner_user_id: 7 }).text()).toBe('admin.accounts.planKind.unknown')
    expect(kind({ platform: 'openai', hosted_plan_kind: null, owner_user_id: 7 }).text()).toBe('admin.accounts.planKind.unknown')
    expect(kind({ platform: 'antigravity', hosted_plan_kind: null, self_onboarded: true }).text()).toBe('admin.accounts.planKind.unknown')
    // An absent field on a hosted Claude account is unknown, not hidden.
    expect(kind({ platform: 'anthropic', self_onboarded: true }).text()).toBe('admin.accounts.planKind.unknown')
    // Not hosted or unsupported platform: no kind badge.
    expect(kind({ platform: 'anthropic', claude_plan_kind: null, owner_user_id: null }).exists()).toBe(false)
    expect(kind({ platform: 'antigravity', hosted_plan_kind: null, owner_user_id: null }).exists()).toBe(false)
    expect(kind({ platform: 'gemini', hosted_plan_kind: null, owner_user_id: 7 }).exists()).toBe(false)
  })
})
