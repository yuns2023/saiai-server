<script setup lang="ts">
/**
 * 申请记录: my self-onboarding applications, newest first; a pending one can be cancelled. Those still worth
 * reading (pending, rejected with a reason, expired) are listed; approved and cancelled ones fold behind one
 * button (an approved account is under 我的号 anyway).
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { hostedApi, type HostedApplication } from '@/api'
import { intlLocale } from '@/i18n'
import { dateTime, shortTime } from '@/lib/format'
import { planKindName } from '@/lib/hosted'
import { platformMeta } from '@/lib/platforms'
import { onboardErrorKey } from '@/lib/selfOnboard'
import { useAppStore } from '@/stores/app'
import ConfirmDialog from './ConfirmDialog.vue'

const props = defineProps<{ items: HostedApplication[] }>()
const emit = defineEmits<{ changed: [app: HostedApplication | null] }>()
const { t, te } = useI18n()
const app = useAppStore()

const sorted = computed(() => [...props.items].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at) || b.id - a.id))
/** Folded by default: approved (the account is on 我的号) and cancelled (my own doing). */
function done(a: HostedApplication): boolean {
  return a.status === 'approved' || a.status === 'cancelled'
}
const showDone = ref(false)
const hiddenCount = computed(() => sorted.value.filter(done).length)
const shown = computed(() => (showDone.value ? sorted.value : sorted.value.filter((a) => !done(a))))
const doneLabel = computed(() =>
  t(sorted.value.some((a) => a.status === 'cancelled') ? 'onboard.apps.showDoneCancelled' : 'onboard.apps.showDone', { n: hiddenCount.value })
)

/** A status this page has no label for (a newer server) reads 其他状态, never the raw code. */
function statusLabel(s: string): string {
  return /^[a-z0-9_]{1,64}$/.test(s) && te(`onboard.apps.status_${s}`) ? t(`onboard.apps.status_${s}`) : t('onboard.apps.statusOther')
}

function statusTag(s: string): string {
  if (s === 'pending') return 'tag-warn'
  if (s === 'approved') return 'tag-ok'
  if (s === 'rejected') return 'tag-bad'
  return 'tag-off'
}

const target = ref<HostedApplication | null>(null)
const busy = ref(false)
/** The application the cancel dialog names: its name, else its number. */
const targetName = computed(() => target.value?.display_name?.trim() || (target.value ? `#${target.value.id}` : ''))

async function confirmCancel(): Promise<void> {
  const a = target.value
  if (!a || busy.value) return
  busy.value = true
  try {
    const updated = await hostedApi.cancelApplication(a.id)
    emit('changed', updated)
    app.notify('ok', t('onboard.apps.cancelled'))
  } catch (e) {
    app.notify('error', t(`onboard.errors.${onboardErrorKey(e)}`))
    // NOT_FOUND / INVALID_STATE: it was handled meanwhile; the parent reloads the list.
    emit('changed', null)
  } finally {
    busy.value = false
    target.value = null
  }
}
</script>

<template>
  <section class="mt-12" aria-labelledby="apps-title" data-testid="apps">
    <h2 id="apps-title" class="text-md font-semibold">{{ t('onboard.apps.title') }}</h2>
    <ul v-if="shown.length" class="mt-3 border-t border-rule-strong">
      <li
        v-for="a in shown"
        :key="a.id"
        class="flex flex-wrap items-start gap-x-6 gap-y-2 border-b border-rule-soft px-3 py-4"
        :data-testid="`app-${a.id}`"
      >
        <div class="min-w-0 flex-1">
          <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span class="min-w-0 truncate font-medium">{{ a.display_name }}</span>
            <span v-if="platformMeta(a.platform)?.badge" class="tag tag-off" data-testid="app-platform">{{ platformMeta(a.platform)?.badge }}</span>
            <span class="tag" :class="statusTag(a.status)" data-testid="app-status">{{ statusLabel(a.status) }}</span>
          </div>
          <div class="mt-1 flex flex-wrap gap-x-4 gap-y-1 text-xs text-ink-3">
            <span v-if="a.upstream_email" class="min-w-0 truncate">{{ a.upstream_email }}</span>
            <span data-testid="app-kind">{{ t('onboard.apps.kind', { kind: planKindName(a.plan_kind) || t('onboard.apps.kindUnknown') }) }}</span>
            <!-- The colon is in the message: full-width in Chinese, ": " in English. -->
            <i18n-t keypath="onboard.apps.proxy" tag="span" scope="global" class="min-w-0 truncate" data-testid="app-proxy">
              <template #proxy><span class="font-mono">{{ a.proxy_display || t('onboard.apps.proxyNone') }}</span></template>
            </i18n-t>
            <span :title="dateTime(a.created_at, intlLocale())">{{ t('onboard.apps.submittedAt', { time: shortTime(a.created_at, intlLocale()) }) }}</span>
            <span v-if="a.reviewed_at" :title="dateTime(a.reviewed_at, intlLocale())">{{ t('onboard.apps.reviewedAt', { time: shortTime(a.reviewed_at, intlLocale()) }) }}</span>
          </div>
          <p v-if="a.status === 'rejected' && a.reject_reason" class="mt-2 max-w-[70ch] text-sm text-ink" data-testid="app-reason">
            {{ t('onboard.apps.rejectReason', { reason: a.reject_reason }) }}
          </p>
          <p v-else-if="a.status === 'expired'" class="mt-2 text-sm text-ink-2">{{ t('onboard.apps.expiredNote') }}</p>
        </div>
        <button
          v-if="a.status === 'pending'"
          type="button"
          class="btn btn-line btn-sm"
          :disabled="busy"
          :data-testid="`app-cancel-${a.id}`"
          @click="target = a"
        >
          {{ t('onboard.apps.cancel') }}
        </button>
      </li>
    </ul>
    <button
      v-if="hiddenCount > 0"
      type="button"
      class="btn btn-quiet btn-sm mt-2 max-sm:min-h-11"
      :aria-expanded="showDone"
      data-testid="apps-show-done"
      @click="showDone = !showDone"
    >
      {{ showDone ? t('onboard.apps.hideDone') : doneLabel }}
    </button>

    <ConfirmDialog
      :open="!!target"
      :title="t('onboard.apps.cancelTitle', { name: targetName })"
      :body="t('onboard.apps.cancelBody')"
      :confirm-label="t('onboard.apps.cancelConfirm')"
      :dismiss-label="t('common.keepIt')"
      danger
      :busy="busy"
      @confirm="confirmCancel"
      @cancel="target = null"
    />
  </section>
</template>
