import type { PaymentConfig } from '@/api/payment'
import type { PaymentConfigUpdate } from '@/api/admin/payment'

/** 'error' means the state is unknown: never show defaults or empty lists in its place. */
export type LoadState = 'loading' | 'ok' | 'error'

const NUMBER_KEYS = ['min_amount', 'max_amount', 'order_timeout_minutes', 'max_pending_orders', 'recharge_fee_rate'] as const

/**
 * True only when the answer carries every payment config field with the right type. A missing key would
 * otherwise leave the form default in place and a later save would store it as if it were the real value.
 */
export function isCompletePaymentConfig(value: unknown): value is PaymentConfig {
  if (!value || typeof value !== 'object') return false
  const record = value as Record<string, unknown>
  if (typeof record.enabled !== 'boolean') return false
  return NUMBER_KEYS.every(key => typeof record[key] === 'number' && Number.isFinite(record[key]))
}

/**
 * Fields the admin changed relative to the last config the server confirmed. The update API applies only
 * the fields it receives, so untouched fields are never written back from a possibly stale form.
 */
export function configChanges(snapshot: PaymentConfig, form: PaymentConfig): PaymentConfigUpdate {
  const changes: Record<string, unknown> = {}
  if (form.enabled !== snapshot.enabled) changes.enabled = form.enabled
  for (const key of NUMBER_KEYS) {
    if (form[key] !== snapshot[key]) changes[key] = form[key]
  }
  return changes as PaymentConfigUpdate
}
