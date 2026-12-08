import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { announcementsApi } from '@/api'
import { isRejected } from '@/api/client'
import type { UserAnnouncement } from '@/types'

export const useNoticesStore = defineStore('notices', () => {
  const items = ref<UserAnnouncement[]>([])
  const loaded = ref(false)
  /** The latest list read failed. The items on hand (if any) are the last ones read, never a claim of "none". */
  const failed = ref(false)

  const unread = computed(() => items.value.filter((a) => !a.read_at))
  /** Unread popup-mode notices are surfaced as a banner on every page. */
  const banner = computed(() => unread.value.find((a) => a.notify_mode === 'popup') ?? null)

  /** Bumped by reset(); a list fetched for a previous account is discarded. */
  let generation = 0
  /**
   * The read in flight. A second load() while one runs (the shell and /notices both read on first open) joins it,
   * so every caller continues with the list that is actually written. Mark-read writes issued meanwhile are kept
   * by readHere, so joining an earlier read never brings a notice back.
   */
  let inflight: { gen: number; promise: Promise<void> } | null = null
  /**
   * Notices marked read in this session (the write in flight or confirmed), with the time used locally. A list
   * read that was issued before the write landed still says unread; these stay read whatever order the answers
   * come in. A refused write drops its id, so the notice shows again on the next read; an unanswered one keeps it.
   */
  const readHere = new Map<number, string>()

  function withLocalReads(list: UserAnnouncement[]): UserAnnouncement[] {
    return list.map((a) => (!a.read_at && readHere.has(a.id) ? { ...a, read_at: readHere.get(a.id)! } : a))
  }

  function load(): Promise<void> {
    if (inflight && inflight.gen === generation) return inflight.promise
    const issuedIn = generation
    let promise: Promise<void> | null = null
    promise = (async () => {
      try {
        const list = await announcementsApi.list()
        if (issuedIn !== generation) return
        items.value = withLocalReads(list)
        failed.value = false
      } catch (e) {
        if (issuedIn === generation) failed.value = true
        throw e
      } finally {
        if (issuedIn === generation) loaded.value = true
        if (inflight?.promise === promise) inflight = null
      }
    })()
    inflight = { gen: issuedIn, promise }
    return promise
  }

  function reset(): void {
    generation++
    inflight = null
    items.value = []
    loaded.value = false
    failed.value = false
    readHere.clear()
  }

  async function markRead(id: number): Promise<void> {
    const issuedIn = generation
    const now = new Date().toISOString()
    readHere.set(id, now)
    items.value = withLocalReads(items.value)
    try {
      await announcementsApi.markRead(id)
    } catch (e) {
      // Read state is cosmetic. Refused: nothing was written, so the next read shows it again. No answer (network,
      // 5xx, 504): it may well have been written; it stays read here, and no list read can bring it back.
      if (issuedIn === generation && isRejected(e)) readHere.delete(id)
    }
  }

  return { items, loaded, failed, unread, banner, load, markRead, reset }
})
