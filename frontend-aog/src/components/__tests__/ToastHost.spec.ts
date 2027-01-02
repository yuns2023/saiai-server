import { beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
import ToastHost from '../ToastHost.vue'

describe('ToastHost', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
  })

  // A sharing refusal is toasted and the card is read again (it may vanish): the toast keeps the way out.
  it('an admin-only error toast carries the contact link; other toasts do not', async () => {
    const app = useAppStore()
    app.settings = { community_url: 'https://t.me/+group' } as PublicSettings
    const w = mount(ToastHost, { global: { plugins: [i18n] } })
    app.notify('error', i18n.global.t('market.errors.MARKET_INVALID_PARAMS'))
    app.notify('error', i18n.global.t('market.errors.generic'))
    app.notify('ok', i18n.global.t('keys.noGroups'))
    await flushPromises()
    const texts = w.findAll('[data-testid=toast-text]')
    expect(texts.map((x) => x.text())).toEqual(['这个号的共享设置有问题。到 Telegram 群找管理员。', '没有成功，请再试一次。', '当前没有可用的套餐。'])
    expect(texts[0].get('a').attributes('href')).toBe('https://t.me/+group')
    expect(texts[1].find('a').exists()).toBe(false)
    // Error toasts use role="alert"; non-error toasts keep role="status".
    expect(w.findAll('[role=alert]')).toHaveLength(2)
    expect(w.findAll('[role=status]')).toHaveLength(1)
  })
})
