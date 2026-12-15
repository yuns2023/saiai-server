import { ref } from 'vue'
import { adminAPI } from '@/api/admin'
import type { Account, CarpoolAPIKeyRef } from '@/types'

/**
 * Admin account deny lists ("this account must never serve these users / API
 * keys") in the edit dialog.
 *
 * - idle: no account; loading: the lists are being read; loaded: the lists
 *   came from the server and may be submitted; unknown: the server did not
 *   return them (read failed / field absent).
 * - Only a loaded state is ever submitted, so an unloaded or unknown state can
 *   never clear the stored lists with [].
 * - A response for an account that is no longer the edited one is ignored.
 */
export type AccountDenyListState = 'idle' | 'loading' | 'loaded' | 'unknown'

export interface AccountDenyListContent {
  userIDs: number[]
  apiKeys: CarpoolAPIKeyRef[]
}

/** Reads both lists from an admin account response; null when either is absent. */
export function readAccountDenyLists(account: Partial<Account> | null | undefined): AccountDenyListContent | null {
  if (!account || !Array.isArray(account.denied_user_ids) || !Array.isArray(account.denied_api_keys)) {
    return null
  }
  return {
    userIDs: [...account.denied_user_ids],
    apiKeys: account.denied_api_keys.map((k) => ({ ...k }))
  }
}

export function useAccountDenyLists(fetchAccount: (id: number) => Promise<Account> = (id) => adminAPI.accounts.getById(id)) {
  const state = ref<AccountDenyListState>('idle')
  const userIDs = ref<number[]>([])
  const apiKeys = ref<CarpoolAPIKeyRef[]>([])
  let generation = 0

  function clear(next: AccountDenyListState) {
    state.value = next
    userIDs.value = []
    apiKeys.value = []
  }

  function reset() {
    generation++
    clear('idle')
  }

  async function load(accountID: number) {
    const mine = ++generation
    clear('loading')
    try {
      const account = await fetchAccount(accountID)
      if (mine !== generation) return
      const lists = account?.id === accountID ? readAccountDenyLists(account) : null
      if (!lists) {
        clear('unknown')
        return
      }
      userIDs.value = lists.userIDs
      apiKeys.value = lists.apiKeys
      state.value = 'loaded'
    } catch {
      if (mine === generation) clear('unknown')
    }
  }

  /** Fields to merge into the update payload ({} unless the lists were loaded). */
  function payload(): { denied_user_ids?: number[]; denied_api_key_ids?: number[] } {
    if (state.value !== 'loaded') return {}
    return {
      denied_user_ids: [...userIDs.value],
      denied_api_key_ids: apiKeys.value.map((k) => k.id)
    }
  }

  return { state, userIDs, apiKeys, load, reset, payload }
}
