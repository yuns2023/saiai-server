/**
 * Messages that end where only an administrator can help. The text says the cause; the view puts the contact
 * sentence (<CommunityLink kind="admin" />: the Telegram group when community_url is set, else the site
 * contact) right after it. Views that show these keys as fixed text add the component directly; views that
 * show an error string built elsewhere ask `needsAdmin(text)`.
 */
import { useI18n } from 'vue-i18n'

export const ADMIN_CONTACT_KEYS = [
  'auth.registerClosed',
  'auth.resetDisabled',
  'auth.oauthErrors.USER_NOT_ACTIVE',
  'apiErrors.USER_NOT_ACTIVE',
  'apiErrors.USER_INACTIVE',
  'apiErrors.REGISTRATION_DISABLED',
  'apiErrors.PASSWORD_RESET_DISABLED',
  'connect.badBaseUrl',
  'connect.codeErrBaseUrl',
  'keys.noGroups',
  'market.notGranted',
  'market.reason_settings',
  'market.reason_not_oauth',
  'market.reason_missing_platform_marker',
  'market.errors.MARKET_INVALID_PARAMS',
  'market.errors.MARKET_PLAN_LOCKED',
  'payouts.errors.OWNER_PAYOUT_OWNER_DISABLED',
  'payouts.errors.OWNER_PAYOUT_PASSWORD_NOT_SET_NO_RESET',
  'onboard.errors.SELF_ONBOARD_IDENTITY_MISSING',
  'onboard.errors.SELF_ONBOARD_ALREADY_HOSTED',
  'onboard.errors.ANTIGRAVITY_OAUTH_NOT_CONFIGURED',
  'billing.fulfilFailed',
  'crypto.addressUnavailable',
  'crypto.noAddress',
  'purchase.unknownHint',
  'purchase.err_inactive'
] as const

/**
 * Whether a shown message ends with one of the admin-only messages, in any of the site's languages (an error
 * kept on screen keeps the language it was shown in after the language is switched). Matching the end of the
 * text also covers a reason appended to a prefix ("这个号暂时不能共享：<reason>"). A false match only adds a help
 * link, never hides anything.
 */
export function useAdminContact(): (text: string | null | undefined) => boolean {
  const { t, availableLocales } = useI18n()
  return (text) => {
    const s = typeof text === 'string' ? text.trim() : ''
    return s !== '' && ADMIN_CONTACT_KEYS.some((k) => availableLocales.some((locale) => s.endsWith(t(k, {}, { locale }))))
  }
}
