import { describe, expect, it } from 'vitest'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'
import {
  PAYOUT_ERROR_CODES,
  canCancel,
  checkPayoutAmount,
  definiteAddressError,
  definiteCreateError,
  explorerTxUrl,
  fillAllAllowed,
  fillAllAmount,
  isFinal,
  laterQuotaDay,
  networkLabel,
  quotaDay,
  nextUtcMidnight,
  openRequest,
  payoutErrorKey,
  shortAddress,
  statusGroup
} from '../payouts'
import type { PayoutRequest } from '@/api/payouts'

const LIMITS = { min: '10.00', max: '200.00', available: '57.239' }

describe('payout amount', () => {
  it('accepts up to 2 decimals within min / max / available, normalised', () => {
    expect(checkPayoutAmount('10', LIMITS)).toEqual({ amount: '10' })
    expect(checkPayoutAmount(' 012.50 ', LIMITS)).toEqual({ amount: '12.5' })
    expect(checkPayoutAmount('57.23', LIMITS)).toEqual({ amount: '57.23' })
  })

  it('refuses more decimals instead of rounding, and every bound', () => {
    expect(checkPayoutAmount('12.345', LIMITS)).toEqual({ problem: 'decimals' })
    expect(checkPayoutAmount('12.300', LIMITS)).toEqual({ problem: 'decimals' })
    for (const bad of ['', 'abc', '1e2', '-5', '0', '0.00', '12.', '.5', '1,000']) expect(checkPayoutAmount(bad, LIMITS)).toEqual({ problem: 'invalid' })
    expect(checkPayoutAmount('9.99', LIMITS)).toEqual({ problem: 'belowMin' })
    expect(checkPayoutAmount('57.24', LIMITS)).toEqual({ problem: 'aboveAvailable' })
    expect(checkPayoutAmount('200.01', { ...LIMITS, available: '1000' })).toEqual({ problem: 'aboveMax' })
    // Longer than the server parses: refused before anything else.
    expect(checkPayoutAmount(`${'0'.repeat(30)}12.5`, LIMITS)).toEqual({ problem: 'invalid' })
    expect(checkPayoutAmount(`${'0'.repeat(27)}12.5`, LIMITS)).toEqual({ amount: '12.5' })
  })

  it('an unknown limit or availability makes any amount uncheckable', () => {
    expect(checkPayoutAmount('20', { ...LIMITS, available: null })).toEqual({ problem: 'unknown' })
    expect(checkPayoutAmount('20', { ...LIMITS, min: null })).toEqual({ problem: 'unknown' })
    expect(checkPayoutAmount('20', { ...LIMITS, max: 'x' })).toEqual({ problem: 'unknown' })
  })

  it('提取全部 = min(available, max) floored to cents; below min is not allowed', () => {
    expect(fillAllAmount('250.129', '200.00')).toBe('200.00')
    expect(fillAllAmount('37.019999', '200.00')).toBe('37.01')
    expect(fillAllAmount('9.999', '200.00')).toBe('9.99')
    expect(fillAllAmount('-3', '200.00')).toBe('0.00')
    expect(fillAllAmount(null, '200.00')).toBeNull()
    expect(fillAllAmount('10', null)).toBeNull()
    expect(fillAllAllowed('9.99', '10.00')).toBe(false)
    expect(fillAllAllowed('10.00', '10.00')).toBe(true)
    expect(fillAllAllowed('0.00', '0.01')).toBe(false)
    expect(fillAllAllowed('20.00', null)).toBe(false)
  })
})

describe('payout status', () => {
  it('maps every server state; cancel only while queued', () => {
    expect(['queued', 'reserved', 'signed', 'confirming', 'review', 'paid', 'refunded', 'cancelled', 'new_state'].map(statusGroup)).toEqual([
      'queued',
      'processing',
      'processing',
      'processing',
      'review',
      'paid',
      'refunded',
      'cancelled',
      'unknown'
    ])
    expect(['queued', 'reserved', 'review'].map(canCancel)).toEqual([true, false, false])
    expect(['paid', 'refunded', 'cancelled'].every(isFinal)).toBe(true)
  })

  it('an unknown status counts as open (the form stays closed)', () => {
    const r = (status: string) => ({ id: 1, status }) as PayoutRequest
    expect(openRequest([r('paid'), r('cancelled')])).toBeNull()
    expect(openRequest([r('paid'), r('something_new')])?.status).toBe('something_new')
  })
})

describe('explorer links and labels', () => {
  it('links only well-formed ids on known networks', () => {
    const tx = `0x${'0f'.repeat(32)}`
    expect(explorerTxUrl('arbitrum-one', tx)).toBe(`https://arbiscan.io/tx/${tx}`)
    const sig = '3'.repeat(87)
    expect(explorerTxUrl('solana-mainnet', sig)).toBe(`https://solscan.io/tx/${sig}`)
    expect(explorerTxUrl('arbitrum-one', 'javascript:alert(1)')).toBeNull()
    expect(explorerTxUrl('solana-mainnet', `${sig}/../x`)).toBeNull()
    expect(explorerTxUrl('base', tx)).toBeNull()
    expect(explorerTxUrl('arbitrum-one', null)).toBeNull()
  })

  it('labels and short addresses', () => {
    expect(networkLabel('arbitrum-one')).toBe('Arbitrum One')
    expect(networkLabel('solana-mainnet')).toBe('Solana')
    expect(networkLabel('other')).toBe('other')
    expect(shortAddress('0x52908400098527886E0F7030069857D2E4169EE7')).toBe('0x5290…9EE7')
    expect(shortAddress('')).toBe('—')
  })

  it('a waiting request counted on a later UTC day names that day; otherwise nothing', () => {
    const now = Date.parse('2026-12-05T23:30:00Z')
    const r = (status: string, quota_day: string | null, claimed_quota_day: string | null) => ({ status, quota_day, claimed_quota_day })
    expect(laterQuotaDay(r('queued', '2026-12-05', '2026-12-06'), now)).toBe('2026-12-06')
    expect(laterQuotaDay(r('reserved', '2026-12-06', null), now)).toBe('2026-12-06')
    // The claimed day wins over the request day.
    expect(laterQuotaDay(r('queued', '2026-12-07', '2026-12-05'), now)).toBeNull()
    expect(laterQuotaDay(r('queued', '2026-12-05', '2026-12-05'), now)).toBeNull()
    expect(laterQuotaDay(r('queued', '2026-12-04', null), now)).toBeNull()
    expect(laterQuotaDay(r('queued', null, null), now)).toBeNull()
    for (const s of ['signed', 'confirming', 'review', 'paid', 'cancelled', 'refunded', 'weird']) {
      expect(laterQuotaDay(r(s, '2026-12-05', '2026-12-06'), now)).toBeNull()
    }
    // Today is the UTC day, not the local one.
    expect(laterQuotaDay(r('queued', '2026-12-06', null), Date.parse('2026-12-06T00:00:01Z'))).toBeNull()
  })

  it('the quota day: claimed day, else request day, else unknown', () => {
    expect(quotaDay({ quota_day: '2026-12-05', claimed_quota_day: '2026-12-06' })).toBe('2026-12-06')
    expect(quotaDay({ quota_day: '2026-12-05', claimed_quota_day: null })).toBe('2026-12-05')
    expect(quotaDay({ quota_day: null, claimed_quota_day: null })).toBeNull()
  })

  it('the next UTC midnight', () => {
    expect(nextUtcMidnight(Date.parse('2026-12-05T23:59:59Z')).toISOString()).toBe('2026-12-06T00:00:00.000Z')
    expect(nextUtcMidnight(Date.parse('2026-12-31T00:00:00Z')).toISOString()).toBe('2027-01-01T00:00:00.000Z')
  })
})

describe('payout errors', () => {
  it('every reason code has a message in both languages', () => {
    const zhErr = (zh as { payouts: { errors: Record<string, string> } }).payouts.errors
    const enErr = (en as { payouts: { errors: Record<string, string> } }).payouts.errors
    for (const code of PAYOUT_ERROR_CODES) {
      expect(zhErr[code], code).toBeTruthy()
      expect(enErr[code], code).toBeTruthy()
    }
  })

  it('reason first, then code; network and unknown fall back', () => {
    expect(payoutErrorKey({ status: 400, reason: 'OWNER_PAYOUT_TOKEN_ACCOUNT_MISSING' })).toBe('payouts.errors.OWNER_PAYOUT_TOKEN_ACCOUNT_MISSING')
    expect(payoutErrorKey({ status: 400, code: 'PASSWORD_INCORRECT' })).toBe('payouts.errors.PASSWORD_INCORRECT')
    expect(payoutErrorKey({ status: 0, code: 'NETWORK' })).toBe('payouts.errors.network')
    expect(payoutErrorKey({ status: 500, reason: 'SOMETHING' })).toBe('payouts.errors.generic')
  })

  it('a create is decided only by a business refusal; network, 5xx, 429 and chain checks stay open', () => {
    expect(definiteCreateError({ status: 409, reason: 'OWNER_PAYOUT_OPEN_REQUEST' })).toBe(true)
    expect(definiteCreateError({ status: 403, reason: 'OWNER_PAYOUT_NOT_AVAILABLE' })).toBe(true)
    expect(definiteCreateError({ status: 409, reason: 'OWNER_PAYOUT_REQUEST_CONFLICT' })).toBe(true)
    expect(definiteCreateError({ status: 400, reason: 'OWNER_PAYOUT_INVALID_REQUEST' })).toBe(true)
    expect(definiteCreateError({ status: 409, reason: 'OWNER_PAYOUT_DESTINATION_CHANGED' })).toBe(true)
    for (const e of [{ status: 0 }, { status: 502 }, { status: 429 }, { status: 503, reason: 'OWNER_PAYOUT_CHAIN_UNAVAILABLE' }, { status: 503, reason: 'OWNER_PAYOUT_UNAVAILABLE' }]) {
      expect(definiteCreateError(e)).toBe(false)
    }
    expect(definiteAddressError({ status: 400, reason: 'PASSWORD_INCORRECT' })).toBe(true)
    expect(definiteAddressError({ status: 0 })).toBe(false)
    expect(definiteAddressError({ status: 503, reason: 'OWNER_PAYOUT_UNAVAILABLE' })).toBe(false)
  })
})
