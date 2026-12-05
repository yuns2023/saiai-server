import { reactive } from 'vue'

/**
 * Payout settings writes, shared by every mount of the admin payout page: a save started on an earlier
 * visit keeps the form disabled on a new one, and its end (any outcome) makes the page on screen read the
 * settings and the queue again. A read sent before a save finished is dropped (`done` changed).
 */
export const payoutSettingsWrites = reactive({ saving: false, done: 0 })
