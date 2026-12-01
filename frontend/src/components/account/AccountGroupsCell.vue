<template>
  <div v-if="adminGroups.length > 0 || listingTag" :class="showAll ? 'relative w-56 max-w-full' : 'relative max-w-56'">
    <!-- 分组容器：固定最大宽度，最多显示2行 -->
    <div :class="['flex flex-wrap gap-1', !showAll && 'max-h-14 overflow-hidden']">
      <!-- 号主挂出的共享：只读，放在最前面，折叠时也始终可见 -->
      <span
        v-if="listingTag"
        data-testid="account-market-listing"
        :title="listingTitle"
        :class="[listingTagClass, showAll ? 'max-w-full' : 'max-w-40']"
      >
        <svg class="h-3 w-3 flex-shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true">
          <path stroke-linecap="round" stroke-linejoin="round" d="M7.5 21 3 16.5m0 0L7.5 12M3 16.5h13.5m0-13.5L21 7.5m0 0L16.5 12M21 7.5H7.5" />
        </svg>
        <span :class="showAll ? 'whitespace-normal break-words [overflow-wrap:anywhere]' : 'truncate'">{{ listingTag }}</span>
      </span>
      <GroupBadge
        v-for="group in displayGroups"
        :key="group.id"
        :name="group.name"
        :platform="group.platform"
        :subscription-type="group.subscription_type"
        :rate-multiplier="group.rate_multiplier"
        :show-rate="false"
        :wrap-name="showAll"
        :class="showAll ? 'max-w-full' : 'max-w-24'"
      />
      <!-- 更多数量徽章 -->
      <button
        v-if="hiddenCount > 0"
        ref="moreButtonRef"
        @click.stop="showPopover = !showPopover"
        class="inline-flex items-center gap-0.5 rounded-md px-1.5 py-0.5 text-xs font-medium bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-300 dark:hover:bg-dark-500 transition-colors cursor-pointer whitespace-nowrap"
      >
        <span>+{{ hiddenCount }}</span>
      </button>
    </div>

    <!-- Popover 显示完整列表 -->
    <Teleport to="body">
      <Transition
        enter-active-class="transition duration-150 ease-out"
        enter-from-class="opacity-0 scale-95"
        enter-to-class="opacity-100 scale-100"
        leave-active-class="transition duration-100 ease-in"
        leave-from-class="opacity-100 scale-100"
        leave-to-class="opacity-0 scale-95"
      >
        <div
          v-if="showPopover"
          ref="popoverRef"
          class="fixed z-50 min-w-48 max-w-96 rounded-lg border border-gray-200 bg-white p-3 shadow-lg dark:border-dark-600 dark:bg-dark-800"
          :style="popoverStyle"
        >
          <div class="mb-2 flex items-center justify-between">
            <span class="text-xs font-medium text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.groupCountTotal', { count: adminGroups.length }) }}
            </span>
            <button
              @click="showPopover = false"
              class="rounded-sm p-0.5 text-gray-400 hover:bg-gray-100 hover:text-gray-600 dark:hover:bg-dark-700 dark:hover:text-gray-300"
            >
              <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                <path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" />
              </svg>
            </button>
          </div>
          <div class="flex flex-wrap gap-1.5 max-h-64 overflow-y-auto">
            <span v-if="listingTag" :title="listingTitle" :class="listingTagClass">{{ listingTag }}</span>
            <GroupBadge
              v-for="group in adminGroups"
              :key="group.id"
              :name="group.name"
              :platform="group.platform"
              :subscription-type="group.subscription_type"
              :rate-multiplier="group.rate_multiplier"
              :show-rate="false"
            />
          </div>
        </div>
      </Transition>
    </Teleport>

    <!-- 点击外部关闭 popover -->
    <div
      v-if="showPopover"
      class="fixed inset-0 z-40"
      @click="showPopover = false"
    />
  </div>
  <span v-else class="text-sm text-gray-400 dark:text-dark-500">-</span>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import GroupBadge from '@/components/common/GroupBadge.vue'
import type { AccountMarketListing, Group } from '@/types'

interface Props {
  // 管理员绑定的分组（account.groups）
  groups: Group[] | null | undefined
  // 号主挂出的共享（account.market_listing）：只读展示，不属于管理员绑定
  marketListing?: AccountMarketListing | null
  // 已加载的分组列表，用来按 id 取挂牌分组的名字
  groupCatalog?: ReadonlyArray<Pick<Group, 'id' | 'name'>> | null
  maxDisplay?: number
  showAll?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  maxDisplay: 4,
  marketListing: null,
  groupCatalog: null
})

const { t } = useI18n()

const moreButtonRef = ref<HTMLElement | null>(null)
const popoverRef = ref<HTMLElement | null>(null)
const showPopover = ref(false)

const adminGroups = computed(() => props.groups ?? [])

const listingTagClass =
  'inline-flex items-center gap-1 rounded-md border border-dashed border-teal-400 bg-teal-50 px-2 py-0.5 text-xs font-medium text-teal-700 dark:border-teal-600 dark:bg-teal-900/20 dark:text-teal-300'

// 挂牌标签文字：「Pro/Standard · 共享 0.04」，固定价档位「Pro/Standard · 共享」
const listingTag = computed(() => {
  const listing = props.marketListing
  if (!listing || listing.status !== 'listed' || !(listing.group_id > 0)) return ''
  const name =
    props.groupCatalog?.find(g => g.id === listing.group_id)?.name ||
    t('admin.accounts.groupFallbackName', { id: listing.group_id })
  return listing.ask_rate
    ? t('admin.accounts.marketListingTag', { name, rate: listing.ask_rate })
    : t('admin.accounts.marketListingTagFixed', { name })
})

// 悬停：完整标签（折叠时文字可能被截断）+ 管理提示
const listingTitle = computed(() => (listingTag.value ? `${listingTag.value}\n${t('admin.accounts.marketListingHint')}` : ''))

// 折叠时可放管理员分组的位置：挂牌标签（max-w-40）在 max-w-56 的格子里独占一行，
// 即占两个分组徽章（max-w-24）的位置，这样 +N 按钮始终留在可见的两行内
const groupSlots = computed(() => Math.max(1, props.maxDisplay - (listingTag.value ? 2 : 0)))

// 显示的分组（最多显示 maxDisplay 个）
const displayGroups = computed(() => {
  if (props.showAll || adminGroups.value.length <= groupSlots.value) {
    return adminGroups.value
  }
  // 留一个位置给 +N 按钮
  return adminGroups.value.slice(0, Math.max(0, groupSlots.value - 1))
})

// 隐藏的数量
const hiddenCount = computed(() => adminGroups.value.length - displayGroups.value.length)

// Popover 位置样式
const popoverStyle = computed(() => {
  if (!moreButtonRef.value) return {}
  const rect = moreButtonRef.value.getBoundingClientRect()
  const viewportHeight = window.innerHeight
  const viewportWidth = window.innerWidth

  let top = rect.bottom + 8
  let left = rect.left

  // 如果下方空间不足，显示在上方
  if (top + 280 > viewportHeight) {
    top = Math.max(8, rect.top - 280)
  }

  // 如果右侧空间不足，向左偏移
  if (left + 384 > viewportWidth) {
    left = Math.max(8, viewportWidth - 392)
  }

  return {
    top: `${top}px`,
    left: `${left}px`
  }
})

// 关闭 popover 的键盘事件
const handleKeydown = (e: KeyboardEvent) => {
  if (e.key === 'Escape') {
    showPopover.value = false
  }
}

onMounted(() => {
  window.addEventListener('keydown', handleKeydown)
})

onUnmounted(() => {
  window.removeEventListener('keydown', handleKeydown)
})
</script>
