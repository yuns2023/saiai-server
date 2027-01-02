<script lang="ts">
/** The one open 更多 menu on the Keys page: opening another closes it. Module state, shared by every instance. */
let closeOpenMenu: (() => void) | null = null
</script>

<script setup lang="ts">
/**
 * 更多 on one key row: the actions a buyer rarely needs — show / copy the full key (only for the usage
 * lookup or handing the key to someone; 接入 sets up Claude Code without it), then enable / disable and
 * delete below a divider. The menu only emits, except Copy, which copies here and says 已复制 in place
 * (the menu stays open so the feedback is seen).
 *
 * Keyboard (as HostedAccountMenu): the button says aria-expanded; opening moves focus to the first item,
 * ArrowUp / ArrowDown / Home / End move between items, Esc or Tab closes it and Esc returns focus to the
 * button; a click outside closes it.
 */
import { nextTick, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { copyText } from '@/lib/clipboard'
import { useAppStore } from '@/stores/app'
import type { ApiKey } from '@/types'
import Icon from './Icon.vue'

const props = defineProps<{
  apiKey: ApiKey
  /** The full key is shown on the row. */
  revealed: boolean
}>()
const emit = defineEmits<{ reveal: []; toggle: []; delete: [] }>()
const { t } = useI18n()
const app = useAppStore()

const open = ref(false)
const copied = ref(false)
const root = ref<HTMLElement | null>(null)
const button = ref<HTMLButtonElement | null>(null)
const menu = ref<HTMLElement | null>(null)
const menuId = `key-more-menu-${props.apiKey.id}`
let copiedTimer: number | undefined

const canToggle = () => props.apiKey.status === 'active' || props.apiKey.status === 'inactive'

function items(): HTMLButtonElement[] {
  return Array.from(menu.value?.querySelectorAll<HTMLButtonElement>('[role=menuitem]:not(:disabled)') ?? [])
}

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

function toggleMenu(): void {
  if (open.value) close()
  else void show()
}

function onKey(e: KeyboardEvent): void {
  if (!open.value) return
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

async function copy(): Promise<void> {
  if (!(await copyText(props.apiKey.key))) {
    app.notify('error', t('keyMenu.copyFailed'))
    return
  }
  copied.value = true
  window.clearTimeout(copiedTimer)
  copiedTimer = window.setTimeout(() => (copied.value = false), 1800)
}

// The row is read again while the menu is open (e.g. Disable became Enable): keep the focus inside the menu.
watch(
  () => [props.apiKey.status, props.revealed] as const,
  async () => {
    if (!open.value) return
    await nextTick()
    if (!menu.value || menu.value.contains(document.activeElement)) return
    items()[0]?.focus()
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
  window.clearTimeout(copiedTimer)
  if (closeOpenMenu === closeQuiet) closeOpenMenu = null
})

// Focus keeps the ring (main.css, [role=menuitem]): the tint alone looks the same as hover.
const itemClass = 'touch-target flex w-full items-center gap-2 px-3 py-2 text-left text-sm'
const plain = 'text-ink hover:bg-blue-wash focus:bg-blue-wash'
const danger = 'text-seal hover:bg-seal-wash focus:bg-seal-wash'
</script>

<template>
  <div ref="root" class="relative shrink-0" @keydown="onKey">
    <button
      ref="button"
      type="button"
      class="btn btn-quiet btn-sm text-ink-2"
      aria-haspopup="menu"
      :aria-expanded="open"
      :aria-controls="open ? menuId : undefined"
      :aria-label="t('keyMenu.moreLabel', { name: apiKey.name })"
      :data-testid="`key-more-${apiKey.id}`"
      @click="toggleMenu"
    >
      <span>{{ t('keyMenu.more') }}</span>
      <Icon name="chevronDown" :size="14" />
    </button>
    <div
      v-if="open"
      :id="menuId"
      ref="menu"
      role="menu"
      :aria-label="t('keyMenu.more')"
      class="absolute right-0 z-20 mt-1 w-max min-w-[12rem] max-w-[calc(100vw-2.5rem)] rounded-md border border-field-line bg-paper py-1 shadow-sm"
      :data-testid="`key-more-menu-${apiKey.id}`"
    >
      <button type="button" role="menuitem" :class="[itemClass, plain]" data-testid="key-reveal" @click="pick(() => emit('reveal'))">
        <Icon :name="revealed ? 'eyeOff' : 'eye'" :size="16" class="shrink-0 text-ink-3" />
        {{ revealed ? t('keyMenu.hide') : t('keyMenu.show') }}
      </button>
      <button type="button" role="menuitem" :class="[itemClass, plain]" data-testid="key-copy" @click="copy">
        <Icon :name="copied ? 'check' : 'copy'" :size="16" class="shrink-0" :class="copied ? 'text-ok' : 'text-ink-3'" />
        <span aria-live="polite">{{ copied ? t('common.copied') : t('keyMenu.copy') }}</span>
      </button>
      <div role="none" class="mt-1 border-t border-rule-soft pt-1">
        <button v-if="canToggle()" type="button" role="menuitem" :class="[itemClass, plain]" data-testid="key-toggle" @click="pick(() => emit('toggle'))">
          {{ apiKey.status === 'active' ? t('keys.disable') : t('keys.enable') }}
        </button>
        <button type="button" role="menuitem" :class="[itemClass, danger]" data-testid="key-delete" @click="pick(() => emit('delete'))">
          {{ t('common.delete') }}
        </button>
      </div>
    </div>
  </div>
</template>
