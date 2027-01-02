<script setup lang="ts">
import { computed, onMounted, ref, useId, watch } from 'vue'

/**
 * A modal confirmation (native <dialog>), named by its title (aria-labelledby) and described by its body
 * (aria-describedby); both ids are per instance, so two dialogs on one page never point at each other.
 * confirmDisabled: only the confirm button is off (the caller says why); the dismiss button stays usable.
 * dismissLabel: the dismiss button's text (default 取消); a dialog whose confirm cancels something says 返回 here,
 * so it never shows two "cancel" buttons.
 * busy: both buttons are off and Esc does not close it (the same rule as the buttons).
 * Closing returns focus to what had it when the dialog opened.
 */
const props = defineProps<{
  open: boolean
  title: string
  body?: string
  confirmLabel: string
  dismissLabel?: string
  danger?: boolean
  busy?: boolean
  confirmDisabled?: boolean
}>()
const emit = defineEmits<{ confirm: []; cancel: [] }>()
const dialog = ref<HTMLDialogElement | null>(null)
const uid = useId()
const titleId = `${uid}-title`
const bodyId = `${uid}-body`
const describedBy = computed(() => (props.body ? bodyId : undefined))

/** What had focus when the dialog opened: focus goes back there when it closes (also where the browser does not). */
let opener: HTMLElement | null = null

function openModal(): void {
  if (dialog.value?.open) return
  opener = document.activeElement instanceof HTMLElement && document.activeElement !== document.body ? document.activeElement : null
  dialog.value?.showModal()
}

onMounted(() => {
  if (props.open) openModal()
})

watch(
  () => props.open,
  (open) => {
    if (open) openModal()
    if (!open && dialog.value?.open) {
      dialog.value.close()
      const back = opener
      opener = null
      if (back?.isConnected && !dialog.value.contains(back)) back.focus()
    }
  }
)

/** Esc: closes like the dismiss button, and like it not while busy (the browser's own close is always prevented). */
function onEsc(): void {
  if (props.busy) return
  emit('cancel')
}
</script>

<template>
  <dialog
    ref="dialog"
    class="m-auto w-[min(26rem,calc(100vw-2rem))] rounded-md border border-rule bg-paper p-0 text-ink backdrop:bg-[rgb(11_18_32/0.45)]"
    :aria-labelledby="titleId"
    :aria-describedby="describedBy"
    @cancel.prevent="onEsc"
  >
    <div class="p-5">
      <h2 :id="titleId" class="text-md font-semibold" data-testid="confirm-dialog-title">{{ title }}</h2>
      <p v-if="body" :id="bodyId" class="mt-2 text-sm text-ink-2">{{ body }}</p>
      <slot />
    </div>
    <div class="flex justify-end gap-2 border-t border-rule-soft px-5 py-3">
      <button type="button" class="btn btn-line max-sm:min-h-11" :disabled="busy" data-testid="confirm-dialog-dismiss" @click="emit('cancel')">{{ dismissLabel || $t('common.cancel') }}</button>
      <button type="button" class="btn max-sm:min-h-11" :class="danger ? 'btn-danger' : 'btn-primary'" :disabled="busy || confirmDisabled" data-testid="confirm-dialog-confirm" @click="emit('confirm')">{{ confirmLabel }}</button>
    </div>
  </dialog>
</template>
