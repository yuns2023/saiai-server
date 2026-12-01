<template>
  <Teleport to="body">
    <Transition name="modal">
      <div
        v-if="show"
        class="modal-overlay"
        :style="zIndexStyle"
        :aria-labelledby="dialogId"
        role="dialog"
        aria-modal="true"
        @click.self="handleClose"
      >
        <!-- Modal panel -->
        <div ref="dialogRef" :class="['modal-content', widthClasses]" @click.stop>
          <!-- Header -->
          <div class="modal-header">
            <h3 :id="dialogId" class="modal-title">
              {{ title }}
            </h3>
            <button
              @click="emit('close')"
              class="-mr-2 rounded-xl p-2 text-gray-400 transition-colors hover:bg-gray-100 hover:text-gray-600 dark:text-dark-500 dark:hover:bg-dark-700 dark:hover:text-dark-300"
              aria-label="Close modal"
            >
              <Icon name="x" size="md" />
            </button>
          </div>

          <!-- Body -->
          <div class="modal-body">
            <slot></slot>
          </div>

          <!-- Footer -->
          <div v-if="$slots.footer" class="modal-footer">
            <slot name="footer"></slot>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script lang="ts">
// Open dialogs: the scroll lock holds while any is open, and each Escape key press goes to
// exactly one of them — the topmost (highest z-index; among equal ones the most recently
// opened), picked once per event by a single shared listener. If that dialog ignores
// Escape, the key is swallowed (nothing underneath closes).
interface OpenDialog {
  order: number
  zIndex: () => number
  onEscape: () => void
}
const openDialogs = new Map<symbol, OpenDialog>()
let openCounter = 0
let escapeListening = false

const handleDocumentEscape = (event: KeyboardEvent) => {
  if (event.key !== 'Escape') return
  let top: OpenDialog | null = null
  for (const dialog of openDialogs.values()) {
    if (!top || dialog.zIndex() > top.zIndex() || (dialog.zIndex() === top.zIndex() && dialog.order > top.order)) {
      top = dialog
    }
  }
  top?.onEscape()
}

const syncEscapeListener = () => {
  if (openDialogs.size > 0 && !escapeListening) {
    document.addEventListener('keydown', handleDocumentEscape)
    escapeListening = true
  } else if (openDialogs.size === 0 && escapeListening) {
    document.removeEventListener('keydown', handleDocumentEscape)
    escapeListening = false
  }
}
</script>

<script setup lang="ts">
import { computed, watch, onUnmounted, ref, nextTick } from 'vue'
import Icon from '@/components/icons/Icon.vue'

// 生成唯一ID以避免多个对话框时ID冲突
let dialogIdCounter = 0
const dialogId = `modal-title-${++dialogIdCounter}`

// 焦点管理
const dialogRef = ref<HTMLElement | null>(null)
let previousActiveElement: HTMLElement | null = null
const scrollLockID = Symbol()

type DialogWidth = 'narrow' | 'normal' | 'wide' | 'extra-wide' | 'full' | 'viewport'

interface Props {
  show: boolean
  title: string
  width?: DialogWidth
  closeOnEscape?: boolean
  closeOnClickOutside?: boolean
  zIndex?: number
}

interface Emits {
  (e: 'close'): void
}

const props = withDefaults(defineProps<Props>(), {
  width: 'normal',
  closeOnEscape: true,
  closeOnClickOutside: false,
  zIndex: 50
})

const emit = defineEmits<Emits>()

// Custom z-index style (overrides the default z-50 from CSS)
const zIndexStyle = computed(() => {
  return props.zIndex !== 50 ? { zIndex: props.zIndex } : undefined
})

const widthClasses = computed(() => {
  // Width guidance: narrow=confirm/short prompts, normal=standard forms,
  // wide=multi-section forms or rich content, extra-wide=analytics/tables,
  // full=full-screen or very dense layouts.
  const widths: Record<DialogWidth, string> = {
    viewport: 'w-full max-w-none',
    narrow: 'max-w-md',
    normal: 'max-w-lg',
    wide: 'w-full sm:max-w-2xl md:max-w-3xl lg:max-w-4xl',
    'extra-wide': 'w-full sm:max-w-3xl md:max-w-4xl lg:max-w-5xl xl:max-w-6xl',
    full: 'w-full sm:max-w-4xl md:max-w-5xl lg:max-w-6xl xl:max-w-7xl'
  }
  return widths[props.width]
})

const handleClose = () => {
  if (props.closeOnClickOutside) {
    emit('close')
  }
}

// Called by the shared listener when this dialog is the topmost one.
const handleEscape = () => {
  if (props.show && props.closeOnEscape) emit('close')
}

// Prevent body scroll when modal is open and manage focus
watch(
  () => props.show,
  async (isOpen) => {
    if (isOpen) {
      // 保存当前焦点元素
      previousActiveElement = document.activeElement as HTMLElement
      // 使用CSS类而不是直接操作style,更易于管理多个对话框
      openDialogs.set(scrollLockID, { order: ++openCounter, zIndex: () => props.zIndex, onEscape: handleEscape })
      syncEscapeListener()
      document.body.classList.add('modal-open')

      // 等待DOM更新后设置焦点到对话框
      await nextTick()
      if (dialogRef.value) {
        const firstFocusable = dialogRef.value.querySelector<HTMLElement>(
          'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])'
        )
        firstFocusable?.focus()
      }
    } else {
      openDialogs.delete(scrollLockID)
      syncEscapeListener()
      if (openDialogs.size === 0) document.body.classList.remove('modal-open')
      // 恢复之前的焦点
      if (previousActiveElement && typeof previousActiveElement.focus === 'function') {
        previousActiveElement.focus()
      }
      previousActiveElement = null
    }
  },
  { immediate: true }
)

onUnmounted(() => {
  // 确保组件卸载时移除滚动锁定
  openDialogs.delete(scrollLockID)
  syncEscapeListener()
  if (openDialogs.size === 0) document.body.classList.remove('modal-open')
})
</script>
