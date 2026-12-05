import { describe, expect, it } from 'vitest'
import { payoutAdminErrorText, payoutNetworkLabel, payoutSettingCents, payoutSettingsProblem, payoutTxUrl, shortPayoutAddress } from '../payouts'

describe('payout admin helpers', () => {
  it('settings amounts follow the server rule (0.01–100000, ≤ 2 decimals)', () => {
    expect(payoutSettingCents('10')).toBe(1000)
    expect(payoutSettingCents('0.01')).toBe(1)
    expect(payoutSettingCents('100000')).toBe(10_000_000)
    for (const bad of ['0', '0.00', '100000.01', '1.234', '-1', '', 'abc', '1e3', '1000000']) expect(payoutSettingCents(bad), bad).toBeNull()
    expect(payoutSettingsProblem({ min: '10', max: '200', cap: '300' })).toBeNull()
    expect(payoutSettingsProblem({ min: '10', max: '200', cap: '200' })).toBeNull()
    expect(payoutSettingsProblem({ min: '10', max: '300', cap: '200' })).toBe('order')
    expect(payoutSettingsProblem({ min: '201', max: '200', cap: '300' })).toBe('order')
    expect(payoutSettingsProblem({ min: 'x', max: '200', cap: '300' })).toBe('min')
    expect(payoutSettingsProblem({ min: '1', max: '', cap: '300' })).toBe('max')
    expect(payoutSettingsProblem({ min: '1', max: '2', cap: '3.333' })).toBe('cap')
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
  })
})
