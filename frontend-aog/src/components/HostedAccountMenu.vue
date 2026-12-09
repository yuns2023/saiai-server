<script lang="ts">
/**
 * The one open 更多 menu on the page: opening another closes it, whatever opened it (pointer, keyboard,
 * a programmatic click()). Module state, shared by every instance.
 */
let closeOpenMenu: (() => void) | null = null
</script>

<script setup lang="ts">
/**
 * 更多 on one account card: the rare account actions, kept out of the way —
 * 查看调用记录, and (servers with self-onboarding, current accounts) pause /
 * resume and 申请停止托管. The menu only emits; the card's parent sends the
 * request (one action at a time on the page: hosted.ownerBusy disables them).
 *
 * Keyboard: the button says aria-expanded; opening moves focus to the first
 * item, ArrowUp / ArrowDown / Home / End move between items, Esc or Tab
 * closes it and Esc returns focus to the button; a click outside closes it.
 */
import { nextTick, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OwnedAccount } from '@/api'
import { accountTitle } from '@/lib/hosted'
import Icon from './Icon.vue'

const props = defineProps<{
  account: OwnedAccount
  /** Pause / resume / stop hosting are offered (current account on a server with self-onboarding). */
  ownerControls: boolean
  /** Another account action is in flight on the page. */
  busy: boolean
}>()
const emit = defineEmits<{ viewUsage: []; owner: [action: 'pause' | 'resume']; withdraw: [] }>()
const { t } = useI18n()

const open = ref(false)
const root = ref<HTMLElement | null>(null)
const button = ref<HTMLButtonElement | null>(null)
const menu = ref<HTMLElement | null>(null)
const menuId = `hosted-more-menu-${props.account.account_id}`

function items(): HTMLButtonElement[] {
  return Array.from(menu.value?.querySelectorAll<HTMLButtonElement>('[role=menuitem]:not(:disabled)') ?? [])
}

/** Closes this menu without moving focus (another menu is opening). */
function closeQuiet(): void {
  close()
}

async function show(): Promise<void> {
  if (closeOpenMenu && closeOpenMenu !== closeQuiet) closeOpenMenu()
  closeOpenMenu = closeQuiet
  open.value = true
  await nextTick()
  items()[0]?.focus()
}

function close(focusButton = false): void {
  if (closeOpenMenu === closeQuiet) closeOpenMenu = null
  if (!open.value) return
  open.value = false
  if (focusButton) button.value?.focus()
}

function toggle(): void {
  if (open.value) close()
  else void show()
}

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    close(true)
    return
  }
  if (e.key === 'Tab') {
    close()
    return
  }
  const list = items()
  if (!list.length) return
  const i = list.indexOf(document.activeElement as HTMLButtonElement)
  let next = -1
  if (e.key === 'ArrowDown') next = (i + 1) % list.length
  else if (e.key === 'ArrowUp') next = (i - 1 + list.length) % list.length
  else if (e.key === 'Home') next = 0
  else if (e.key === 'End') next = list.length - 1
  if (next >= 0) {
    e.preventDefault()
    list[next].focus()
  }
}

/** An item: close first (focus back on the button, so it is not lost when the menu unmounts), then act. */
function pick(run: () => void): void {
  close(true)
  run()
}

// The list is read again while the menu is open (e.g. Pause became Resume, or stopping removed the account
// actions): keep the focus inside the menu, on the first item still there, so Esc and the arrows keep working.
watch(
  () => [props.account.owner_paused, props.account.withdraw_requested, props.ownerControls, props.busy] as const,
  async () => {
    if (!open.value) return
    await nextTick()
    if (!menu.value || menu.value.contains(document.activeElement)) return
    const first = items()[0]
    if (first) first.focus()
    else close(true)
  }
)

function onDocPointer(e: Event): void {
  if (root.value && !root.value.contains(e.target as Node)) close()
}
watch(open, (v) => {
  if (v) document.addEventListener('pointerdown', onDocPointer, true)
  else document.removeEventListener('pointerdown', onDocPointer, true)
})
onUnmounted(() => {
  document.removeEventListener('pointerdown', onDocPointer, true)
  if (closeOpenMenu === closeQuiet) closeOpenMenu = null
})
</script>

<template>
  <div ref="root" class="relative shrink-0" @keydown="onKey">
    <button
      ref="button"
      type="button"
      class="btn btn-quiet btn-sm text-ink-2 max-sm:min-h-11"
      aria-haspopup="menu"
      :aria-expanded="open"
      :aria-controls="open ? menuId : undefined"
      :aria-label="t('hosted.moreLabel', { name: accountTitle(account, t) })"
      :data-testid="`hosted-more-${account.account_id}`"
      @click="toggle"
    >
      <span>{{ t('hosted.more') }}</span>
      <Icon name="chevronDown" :size="14" />
    </button>
    <div
      v-if="open"
      :id="menuId"
      ref="menu"
      role="menu"
      :aria-label="t('hosted.more')"
      class="absolute right-0 z-20 mt-1 min-w-[13rem] rounded-md border border-rule bg-paper py-1 shadow-lg"
      :data-testid="`hosted-more-menu-${account.account_id}`"
    >
      <button
        type="button"
        role="menuitem"
        class="block w-full px-3 py-2 text-left max-sm:min-h-11 text-sm text-ink hover:bg-blue-wash focus:bg-blue-wash focus:outline-none"
        :data-testid="`hosted-view-usage-${account.account_id}`"
        @click="pick(() => emit('viewUsage'))"
      >
        {{ t('hosted.viewUsage') }}
      </button>
      <div v-if="ownerControls && !account.withdraw_requested" role="none" class="border-t border-rule-soft pt-1 mt-1" :data-testid="`hosted-owner-${account.account_id}`">
        <button
          v-if="account.owner_paused"
          type="button"
          role="menuitem"
          class="block w-full px-3 py-2 text-left max-sm:min-h-11 text-sm text-ink hover:bg-blue-wash focus:bg-blue-wash focus:outline-none disabled:cursor-not-allowed disabled:opacity-50"
          :disabled="busy"
          data-testid="hosted-resume"
          @click="pick(() => emit('owner', 'resume'))"
        >
          {{ t('hosted.resume') }}
          <span class="block text-xs text-ink-3">{{ t('hosted.resumeHint') }}</span>
        </button>
        <button
          v-else
          type="button"
          role="menuitem"
          class="block w-full px-3 py-2 text-left max-sm:min-h-11 text-sm text-ink hover:bg-blue-wash focus:bg-blue-wash focus:outline-none disabled:cursor-not-allowed disabled:opacity-50"
          :disabled="busy"
          data-testid="hosted-pause"
          @click="pick(() => emit('owner', 'pause'))"
        >
          {{ t('hosted.pause') }}
          <span class="block text-xs text-ink-3">{{ t('hosted.pauseHint') }}</span>
        </button>
        <button
          type="button"
          role="menuitem"
          class="block w-full px-3 py-2 text-left max-sm:min-h-11 text-sm text-seal hover:bg-seal-wash focus:bg-seal-wash focus:outline-none disabled:cursor-not-allowed disabled:opacity-50"
          :disabled="busy"
          data-testid="hosted-withdraw"
          @click="pick(() => emit('withdraw'))"
        >
          {{ t('hosted.withdraw') }}
          <span class="block text-xs text-ink-3">{{ t('hosted.withdrawHint') }}</span>
        </button>
      </div>
    </div>
  </div>
</template>
