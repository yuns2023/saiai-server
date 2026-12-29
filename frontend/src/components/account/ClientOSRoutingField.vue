<script setup lang="ts">
import { useI18n } from 'vue-i18n'

export type ClientOSRoutingMode = 'off' | 'prefer' | 'strict'
export type ClientOSFamily = 'windows' | 'macos' | 'linux'

const OS_OPTIONS: readonly ClientOSFamily[] = ['windows', 'macos', 'linux']

const props = withDefaults(
  defineProps<{
    mode: ClientOSRoutingMode
    targets: ClientOSFamily[]
    disabled?: boolean
    idPrefix?: string
    showHeader?: boolean
  }>(),
  {
    disabled: false,
    idPrefix: 'client-os-routing',
    showHeader: true,
  }
)

const emit = defineEmits<{
  'update:mode': [value: ClientOSRoutingMode]
  'update:targets': [value: ClientOSFamily[]]
}>()

const { t } = useI18n()

const onModeChange = (event: Event) => {
  const value = (event.target as HTMLSelectElement).value as ClientOSRoutingMode
  emit('update:mode', value)
  if (value === 'off') {
    emit('update:targets', [])
  }
}

const toggleTarget = (os: ClientOSFamily) => {
  if (props.disabled) return
  const next = new Set<ClientOSFamily>(props.targets)
  if (next.has(os)) {
    next.delete(os)
  } else {
    next.add(os)
  }
  emit(
    'update:targets',
    OS_OPTIONS.filter((item) => next.has(item))
  )
}

const osLabel = (os: ClientOSFamily) => {
  if (os === 'windows') return t('admin.accounts.clientOSRouting.osWindows')
  if (os === 'macos') return t('admin.accounts.clientOSRouting.osMacOS')
  return t('admin.accounts.clientOSRouting.osLinux')
}
</script>

<template>
  <div>
    <template v-if="showHeader">
      <label class="input-label" :for="`${idPrefix}-mode`">
        {{ t('admin.accounts.clientOSRouting.label') }}
      </label>
      <p class="mb-2 text-xs text-gray-500 dark:text-gray-400">
        {{ t('admin.accounts.clientOSRouting.desc') }}
      </p>
    </template>

    <select
      :id="`${idPrefix}-mode`"
      :value="mode"
      :disabled="disabled"
      data-testid="client-os-routing-mode-select"
      class="input"
      :class="disabled && 'cursor-not-allowed opacity-50'"
      @change="onModeChange"
    >
      <option value="off">{{ t('admin.accounts.clientOSRouting.modeOff') }}</option>
      <option value="prefer">{{ t('admin.accounts.clientOSRouting.modePrefer') }}</option>
      <option value="strict">{{ t('admin.accounts.clientOSRouting.modeStrict') }}</option>
    </select>

    <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
      {{
        mode === 'prefer'
          ? t('admin.accounts.clientOSRouting.modePreferHint')
          : mode === 'strict'
            ? t('admin.accounts.clientOSRouting.modeStrictHint')
            : t('admin.accounts.clientOSRouting.modeOffHint')
      }}
    </p>

    <div v-if="mode !== 'off'" class="mt-3">
      <span class="mb-1.5 block text-xs font-medium text-gray-700 dark:text-gray-300">
        {{ t('admin.accounts.clientOSRouting.targetsLabel') }}
      </span>
      <div class="flex flex-wrap gap-3">
        <label
          v-for="os in OS_OPTIONS"
          :key="os"
          class="inline-flex items-center gap-1.5 text-sm text-gray-700 dark:text-gray-200"
          :class="disabled ? 'cursor-not-allowed opacity-50' : 'cursor-pointer'"
        >
          <input
            type="checkbox"
            :checked="targets.includes(os)"
            :disabled="disabled"
            :data-testid="`client-os-routing-target-${os}`"
            class="rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500"
            @change="toggleTarget(os)"
          />
          <span>{{ osLabel(os) }}</span>
        </label>
      </div>
    </div>
  </div>
</template>
