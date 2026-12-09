import { reactive } from 'vue'

/**
 * Payout admin writes (settings saves and approve / reject decisions), shared by every mount of the admin payout
 * page: a save or a decision started on an earlier visit keeps its buttons disabled on a new one (`saving`,
 * `deciding` = the request id in flight), and its end (any outcome) makes the page on screen read the settings, the
 * queue and the pending count again. A read sent before a write finished is dropped (`done` changed).
 */
export const payoutSettingsWrites = reactive({ saving: false, deciding: null as number | null, done: 0 })
