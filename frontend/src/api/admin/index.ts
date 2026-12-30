/**
 * Admin API barrel export
 * Centralized exports for all admin API modules
 */

import dashboardAPI from './dashboard'
import usersAPI from './users'
import groupsAPI from './groups'
import accountsAPI from './accounts'
import proxiesAPI from './proxies'
import redeemAPI from './redeem'
import promoAPI from './promo'
import announcementsAPI from './announcements'
import settingsAPI from './settings'
import modelPricingAPI from './modelPricing'
import subscriptionsAPI from './subscriptions'
import usageAPI from './usage'
import userAttributesAPI from './userAttributes'
import opsAPI from './ops'
import errorPassthroughAPI from './errorPassthrough'
import dataManagementAPI from './dataManagement'
import apiKeysAPI from './apiKeys'
import backupAPI from './backup'
import paymentAPI from './payment'
import accessLevelsAPI from './accessLevels'
import cryptoPayAPI from './cryptoPay'
import hostedApplicationsAPI from './hostedApplications'
import marketAPI from './market'
import claudeDevicePlatformAPI from './claudeDevicePlatform'
import antigravityAPI from './antigravity'
import grokAPI from './grok'

/**
 * Unified admin API object for convenient access
 */
export const adminAPI = {
  dashboard: dashboardAPI,
  users: usersAPI,
  groups: groupsAPI,
  accounts: accountsAPI,
  proxies: proxiesAPI,
  redeem: redeemAPI,
  promo: promoAPI,
  announcements: announcementsAPI,
  settings: settingsAPI,
  modelPricing: modelPricingAPI,
  subscriptions: subscriptionsAPI,
  usage: usageAPI,
  userAttributes: userAttributesAPI,
  ops: opsAPI,
  errorPassthrough: errorPassthroughAPI,
  dataManagement: dataManagementAPI,
  apiKeys: apiKeysAPI,
  backup: backupAPI,
  payment: paymentAPI,
  accessLevels: accessLevelsAPI,
  cryptoPay: cryptoPayAPI,
  hostedApplications: hostedApplicationsAPI,
  market: marketAPI,
  claudeDevicePlatform: claudeDevicePlatformAPI,
  antigravity: antigravityAPI,
  grok: grokAPI
}

export {
  dashboardAPI,
  usersAPI,
  groupsAPI,
  accountsAPI,
  proxiesAPI,
  redeemAPI,
  promoAPI,
  announcementsAPI,
  settingsAPI,
  modelPricingAPI,
  subscriptionsAPI,
  usageAPI,
  userAttributesAPI,
  opsAPI,
  errorPassthroughAPI,
  dataManagementAPI,
  apiKeysAPI,
  backupAPI,
  paymentAPI,
  accessLevelsAPI,
  cryptoPayAPI,
  hostedApplicationsAPI,
  marketAPI,
  claudeDevicePlatformAPI,
  antigravityAPI,
  grokAPI
}

export type { PaymentProvider, PaymentProviderInput, PaymentConfigUpdate, AdminPaymentOrder } from './payment'

export default adminAPI

// Re-export types used by components
export type { BalanceHistoryItem } from './users'
export type { ErrorPassthroughRule, CreateRuleRequest, UpdateRuleRequest } from './errorPassthrough'
export type { BackupAgentHealth, DataManagementConfig } from './dataManagement'
