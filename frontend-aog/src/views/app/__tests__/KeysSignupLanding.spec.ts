/** /keys?new=1 is where a new account lands: failed first reads must not read as "no plan" or hide the new key. */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { ApiKey, Group } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn(), create: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: api.list, create: api.create, update: vi.fn(), remove: vi.fn() },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: { new: '1' } }), useRouter: () => ({ replace: vi.fn(() => Promise.resolve()), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'

const group = { id: 1, name: 'Claude', platform: 'anthropic', rate_multiplier: 1, hosted_usage_enabled: false, subscription_type: 'standard' } as Group
const created = { id: 7, name: 'My key', key: 'sk-' + 'test-7-' + 'abcdefghijklmnop', group_id: 1, group, status: 'active', quota: 0, quota_used: 0, ip_whitelist: [], ip_blacklist: [], expires_at: null, expired: false } as unknown as ApiKey
const page = (items: ApiKey[]) => ({ items, page: 1, pages: 1, total: items.length })
const NETWORK = { status: 0, code: 'NETWORK' }

const ConnectStub = defineComponent({
  props: { apiKeyId: Number },
  setup: (p) => () => h('div', { 'data-testid': `connect-stub-${p.apiKeyId}` })
})

async function mountKeys() {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  const w = mount(KeysView, {
    attachTo: document.body,
    global: { plugins: [i18n], stubs: { RouterLink: { template: '<a><slot /></a>' }, Pager: true, ConnectPanel: ConnectStub } }
  })
  await flushPromises()
  return w
}

enableAutoUnmount(afterEach)

describe('KeysView landing with the new-key form open', () => {
  it('a failed plan read says load failed with 重试, never "no plan is offered"', async () => {
    api.list.mockReset().mockResolvedValue(page([]))
    api.available.mockReset().mockRejectedValue(NETWORK)
    api.rates.mockReset().mockResolvedValue({})
    const w = await mountKeys()
    expect(w.text()).toContain(i18n.global.t('common.loadFailed'))
    expect(w.text()).not.toContain(i18n.global.t('keys.noGroups'))
  })

  it('plans read fine but none offered: "no plan" is said', async () => {
    api.list.mockReset().mockResolvedValue(page([]))
    api.available.mockReset().mockResolvedValue([])
    api.rates.mockReset().mockResolvedValue({})
    const w = await mountKeys()
    expect(w.text()).toContain(i18n.global.t('keys.noGroups'))
  })

  it('the first list read failed, the key is created and the list reads now: the list and its 接入 panel show', async () => {
    api.list.mockReset().mockRejectedValueOnce(NETWORK).mockResolvedValue(page([created]))
    api.available.mockReset().mockResolvedValue([group])
    api.rates.mockReset().mockResolvedValue({})
    api.create.mockReset().mockResolvedValue(created)
    const w = await mountKeys()
    expect(w.text()).toContain(i18n.global.t('common.loadFailed'))
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(w.text()).not.toContain(i18n.global.t('common.loadFailed'))
    expect(w.find('[data-testid=connect-stub-7]').exists()).toBe(true)
  })

  it('list then plans failed on 重试, key created, list reads but plans still fail: the load-failed line and 重试 stay', async () => {
    api.list.mockReset().mockRejectedValueOnce(NETWORK).mockRejectedValueOnce(NETWORK).mockResolvedValue(page([created]))
    api.available.mockReset().mockResolvedValueOnce([group]).mockRejectedValue(NETWORK)
    api.rates.mockReset().mockResolvedValue({})
    api.create.mockReset().mockResolvedValue(created)
    const w = await mountKeys()
    await w.findAll('button').find((b) => b.text() === i18n.global.t('common.retry'))!.trigger('click')
    await flushPromises()
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(w.text()).toContain(i18n.global.t('common.loadFailed'))
  })

  it('重试 pressed while the post-create plan read runs and its read fails: the newer failure stays shown', async () => {
    api.list.mockReset().mockRejectedValueOnce(NETWORK).mockResolvedValue(page([created]))
    let releaseOld!: (v: Group[]) => void
    api.available
      .mockReset()
      .mockResolvedValueOnce([group])
      .mockReturnValueOnce(new Promise<Group[]>((res) => (releaseOld = res)))
      .mockRejectedValue(NETWORK)
    api.rates.mockReset().mockResolvedValue({})
    api.create.mockReset().mockResolvedValue(created)
    const w = await mountKeys()
    await w.get('form').trigger('submit')
    await flushPromises()
    // The post-create plan read is pending; 重试 starts a whole-page read whose plan read fails.
    await w.findAll('button').find((b) => b.text() === i18n.global.t('common.retry'))!.trigger('click')
    await flushPromises()
    releaseOld([group])
    await flushPromises()
    expect(w.text()).toContain(i18n.global.t('common.loadFailed'))
  })
})
