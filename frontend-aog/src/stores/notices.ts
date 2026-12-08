import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { announcementsApi } from '@/api'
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
  /** Only the latest list read may write (a retry can overlap the shell's first read). */
  let loadSeq = 0
  /**
   * Notices marked read in this session (the write in flight or confirmed), with the time used locally. A list
   * read that was issued before the write landed still says unread; these stay read whatever order the answers
   * come in. A failed write drops its id, so the notice shows again on the next read.
   */
  const readHere = new Map<number, string>()

  function withLocalReads(list: UserAnnouncement[]): UserAnnouncement[] {
    return list.map((a) => (!a.read_at && readHere.has(a.id) ? { ...a, read_at: readHere.get(a.id)! } : a))
  }

  async function load(): Promise<void> {
    const issuedIn = generation
    const seq = ++loadSeq
    try {
      const list = await announcementsApi.list()
      if (issuedIn !== generation || seq !== loadSeq) return
      items.value = withLocalReads(list)
      failed.value = false
    } catch (e) {
      if (issuedIn === generation && seq === loadSeq) failed.value = true
      throw e
    } finally {
      if (issuedIn === generation && seq === loadSeq) loaded.value = true
    }
  }

  function reset(): void {
    generation++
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
    } catch {
      // Read state is cosmetic; a failed write just shows it again next load.
      if (issuedIn === generation) readHere.delete(id)
    }
  }

  return { items, loaded, failed, unread, banner, load, markRead, reset }
})
