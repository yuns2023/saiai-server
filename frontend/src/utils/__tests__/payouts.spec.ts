import { describe, expect, it } from 'vitest'
import { definiteDecisionError, payoutAdminErrorText, payoutNetworkLabel, payoutSettingCents, payoutSettingsProblem, payoutTxUrl, shortPayoutAddress } from '../payouts'

describe('payout admin helpers', () => {
  it('settings amounts follow the server rule (0.01–100000, ≤ 2 decimals)', () => {
    expect(payoutSettingCents('10')).toBe(1000)
    expect(payoutSettingCents('0.01')).toBe(1)
    expect(payoutSettingCents('100000')).toBe(10_000_000)
    for (const bad of ['0', '0.00', '100000.01', '1.234', '-1', '', 'abc', '1e3', '1000000']) expect(payoutSettingCents(bad), bad).toBeNull()
    expect(payoutSettingsProblem({ min: '10', threshold: '200' })).toBeNull()
    expect(payoutSettingsProblem({ min: '200', threshold: '200' })).toBeNull()
    expect(payoutSettingsProblem({ min: '201', threshold: '200' })).toBe('order')
    expect(payoutSettingsProblem({ min: 'x', threshold: '200' })).toBe('min')
    expect(payoutSettingsProblem({ min: '1', threshold: '' })).toBe('threshold')
    expect(payoutSettingsProblem({ min: '1', threshold: '3.333' })).toBe('threshold')
    expect(payoutSettingsProblem({ min: '1', threshold: '100000.01' })).toBe('threshold')
  })

  it('labels, short addresses and explorer links', () => {
    expect(payoutNetworkLabel('arbitrum-one')).toBe('Arbitrum One')
    expect(payoutNetworkLabel('solana-mainnet')).toBe('Solana')
    expect(payoutNetworkLabel(null)).toBe('—')
    expect(shortPayoutAddress('0x52908400098527886E0F7030069857D2E4169EE7')).toBe('0x5290…9EE7')
    const tx = `0x${'1a'.repeat(32)}`
    expect(payoutTxUrl('arbitrum-one', tx)).toBe(`https://arbiscan.io/tx/${tx}`)
    expect(payoutTxUrl('solana-mainnet', '4'.repeat(88))).toBe(`https://solscan.io/tx/${'4'.repeat(88)}`)
    expect(payoutTxUrl('arbitrum-one', 'javascript:alert(1)')).toBeNull()
    expect(payoutTxUrl('solana-mainnet', tx)).toBeNull()
  })

  it('error text: known code, else the server message, else the fallback', () => {
    const t = (k: string) => k
    expect(payoutAdminErrorText({ reason: 'OWNER_PAYOUT_INVALID_SETTINGS', message: 'x' }, t, 'f')).toBe('market.payouts.errors.OWNER_PAYOUT_INVALID_SETTINGS')
    expect(payoutAdminErrorText({ message: ' db down ' }, t, 'f')).toBe('db down')
    expect(payoutAdminErrorText(null, t, 'f')).toBe('f')
    expect(payoutAdminErrorText({ reason: 'OWNER_PAYOUT_DECISION_CONFLICT' }, t, 'f')).toBe('market.payouts.errors.OWNER_PAYOUT_DECISION_CONFLICT')
  })

  it('a decision is definitely not applied only on a 4xx with a known reason', () => {
    for (const reason of ['OWNER_PAYOUT_DECISION_CONFLICT', 'OWNER_PAYOUT_NOT_PENDING_APPROVAL', 'OWNER_PAYOUT_NOT_FOUND', 'OWNER_PAYOUT_NETWORK_FROZEN']) {
      expect(definiteDecisionError({ status: 409, reason }), reason).toBe(true)
    }
    expect(definiteDecisionError({ status: 503, reason: 'OWNER_PAYOUT_DECISION_CONFLICT' })).toBe(false)
    expect(definiteDecisionError({ status: 0, code: 'NETWORK' })).toBe(false)
    expect(definiteDecisionError({ status: 409, reason: 'SOMETHING_ELSE' })).toBe(false)
    expect(definiteDecisionError({ status: 500 })).toBe(false)
  })
})
