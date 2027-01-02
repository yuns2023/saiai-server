<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import Icon from './Icon.vue'

/** guard: checked at click time; returning false copies nothing (e.g. a one-time command that just expired). */
const props = defineProps<{ value: string; label?: string; small?: boolean; primary?: boolean; guard?: () => boolean }>()
const { t } = useI18n()
const app = useAppStore()
const copied = ref(false)
let timer: number | undefined

async function copy(): Promise<void> {
  if (props.guard && !props.guard()) return
  try {
    await navigator.clipboard.writeText(props.value)
  } catch {
    // Insecure context fallback.
    const area = document.createElement('textarea')
    area.value = props.value
    area.setAttribute('readonly', '')
    area.style.position = 'fixed'
    area.style.opacity = '0'
    document.body.appendChild(area)
    let ok = false
    try {
      area.select()
      ok = document.execCommand('copy')
    } catch {
      ok = false
    } finally {
      area.remove()
    }
    if (!ok) {
      app.notify('error', t('common.copyFailed'))
      return
    }
  }
  copied.value = true
  window.clearTimeout(timer)
  timer = window.setTimeout(() => (copied.value = false), 1800)
}
</script>

<template>
  <button type="button" class="btn" :class="[primary ? 'btn-primary' : 'btn-line', small && 'btn-sm']" @click="copy">
    <Icon :name="copied ? 'check' : 'copy'" :size="small ? 14 : 16" :class="copied && !primary && 'text-ok'" />
    <span>{{ copied ? t('common.copied') : (label ?? t('common.copy')) }}</span>
  </button>
</template>
