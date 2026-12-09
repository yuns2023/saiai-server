import { reactive } from 'vue'

/**
 * Payout admin writes (settings saves and approve / reject decisions), shared by every mount of the admin payout
 * page: a save or a decision started on an earlier visit keeps its buttons disabled on a new one (`saving`,
 * `deciding` = the request id in flight), and its end (any outcome) makes the page on screen read again: the
 * settings, the queue and the pending count after a save (`done`), the queue and the count after a decision
 * (`decided`). A read sent before such a write finished is dropped.
 */
export const payoutSettingsWrites = reactive({ saving: false, deciding: null as number | null, done: 0, decided: 0 })
