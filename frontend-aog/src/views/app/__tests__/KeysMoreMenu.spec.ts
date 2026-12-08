import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { ApiKey, Group } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn(), create: vi.fn(), update: vi.fn(), remove: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: api.list, create: api.create, update: api.update, remove: api.remove },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'

const group = { id: 1, name: 'Claude', platform: 'anthropic', rate_multiplier: 1, hosted_usage_enabled: false } as Group
const FULL = (id: number) => `sk-test-${id}-abcdefghijklmnop`
function key(id: number, status = 'active'): ApiKey {
  return { id, name: `k${id}`, key: FULL(id), group_id: 1, group, status, quota: 0, quota_used: 0, ip_whitelist: [], ip_blacklist: [] } as unknown as ApiKey
}

/** jsdom has no <dialog>.showModal; render the confirm dialog inline while open. */
const DialogStub = defineComponent({
  props: { open: Boolean, title: String, body: String, confirmLabel: String, danger: Boolean, busy: Boolean },
  emits: ['confirm', 'cancel'],
  setup(props, { emit }) {
    return () =>
      props.open
        ? h('div', { 'data-testid': 'confirm' }, [
            h('p', props.title),
            h('button', { 'data-testid': 'confirm-yes', onClick: () => emit('confirm') }, 'yes'),
            h('button', { 'data-testid': 'confirm-no', onClick: () => emit('cancel') }, 'no')
          ])
        : null
  }
})

enableAutoUnmount(afterEach)

async function mountKeys(items: ApiKey[] = [key(1), key(2)], locale: 'en' | 'zh' = 'en') {
  api.list.mockReset().mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
  api.available.mockReset().mockResolvedValue([group])
  api.rates.mockReset().mockResolvedValue({})
  api.update.mockReset()
  api.remove.mockReset()
  api.create.mockReset()
  setActivePinia(createPinia())
  i18n.global.locale.value = locale
  const w = mount(KeysView, {
    attachTo: document.body,
    global: { plugins: [i18n], stubs: { RouterLink: { template: '<a><slot /></a>' }, Pager: true, ConnectPanel: true, ConfirmDialog: DialogStub } }
  })
  await flushPromises()
  return w
}

const more = (w: VueWrapper, id: number) => w.get(`[data-testid=key-more-${id}]`)
const menu = (w: VueWrapper, id: number) => w.find(`[data-testid=key-more-menu-${id}]`)
async function openMenu(w: VueWrapper, id: number) {
  await more(w, id).trigger('click')
  await flushPromises()
  return w.get(`[data-testid=key-more-menu-${id}]`)
}

describe('KeysView row: Connect first, the full key behind More', () => {
  let writeText: ReturnType<typeof vi.fn>
  beforeEach(() => {
    writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
  })

  it('Connect is always the primary button and stays a toggle', async () => {
    const w = await mountKeys()
    const connect = w.get('[data-testid=key-connect-1]')
    expect(connect.classes()).toContain('btn-primary')
    expect(connect.attributes('aria-expanded')).toBe('false')
    await connect.trigger('click')
    expect(w.get('[data-testid=key-connect-1]').classes()).toContain('btn-primary')
    expect(w.get('[data-testid=key-connect-1]').attributes('aria-expanded')).toBe('true')
    expect(w.findComponent({ name: 'ConnectPanel' }).exists()).toBe(true)
    await w.get('[data-testid=key-connect-1]').trigger('click')
    expect(w.get('[data-testid=key-connect-1]').attributes('aria-expanded')).toBe('false')
    expect(w.findComponent({ name: 'ConnectPanel' }).exists()).toBe(false)
  })

  it('the key line shows only the masked key: no eye, no copy button outside the menu', async () => {
    const w = await mountKeys([key(1)])
    expect(w.text()).not.toContain(FULL(1))
    expect(w.get('[data-testid=key-masked]').text()).not.toBe(FULL(1))
    expect(w.find('[data-testid=key-full]').exists()).toBe(false)
    expect(w.find('[data-testid=key-full-note]').exists()).toBe(false)
    expect(w.findAll('button').map((b) => b.text())).not.toContain('Copy')
    expect(w.find('button[aria-label="Show key"]').exists()).toBe(false)
    // Edit stays visible; Disable / Delete are not on the row.
    const rowButtons = w.findAll('li button').map((b) => b.text())
    expect(rowButtons).toContain('Edit')
    expect(rowButtons).not.toContain('Disable')
    expect(rowButtons).not.toContain('Delete')
  })

  it('More: show / hide the full key with the note, copy the full key with the copied feedback', async () => {
    const w = await mountKeys([key(1)])
    let m = await openMenu(w, 1)
    expect(more(w, 1).attributes('aria-expanded')).toBe('true')
    expect(m.findAll('[role=menuitem]').map((b) => b.text())).toEqual(['Show full key', 'Copy full key', 'Disable', 'Delete'])
    expect(document.activeElement).toBe(m.get('[data-testid=key-reveal]').element)

    await m.get('[data-testid=key-reveal]').trigger('click')
    await flushPromises()
    expect(menu(w, 1).exists()).toBe(false)
    expect(document.activeElement).toBe(more(w, 1).element)
    expect(w.get('[data-testid=key-full]').text()).toBe(FULL(1))
    expect(w.find('[data-testid=key-masked]').exists()).toBe(false)
    const note = w.get('[data-testid=key-full-note]').text()
    expect(note).toBe('Only needed to check usage on the lookup page or to give this key to someone. For Claude Code, use “Set up” instead.')

    m = await openMenu(w, 1)
    const copy = m.get('[data-testid=key-copy]')
    await copy.trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith(FULL(1))
    expect(w.get('[data-testid=key-copy]').text()).toBe('Copied')
    expect(menu(w, 1).exists()).toBe(true)

    await w.get('[data-testid=key-reveal]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=key-full]').exists()).toBe(false)
    expect(w.find('[data-testid=key-full-note]').exists()).toBe(false)
    m = await openMenu(w, 1)
    expect(m.get('[data-testid=key-reveal]').text()).toBe('Show full key')
  })

  it('copying works while the key is hidden and copies the full key, never the masked one', async () => {
    const w = await mountKeys([key(1)])
    const m = await openMenu(w, 1)
    await m.get('[data-testid=key-copy]').trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenCalledTimes(1)
    expect(writeText.mock.calls[0][0]).toBe(FULL(1))
  })

  it('a failed copy says so and does not claim it was copied', async () => {
    writeText.mockRejectedValue(new Error('denied'))
    // Like a browser, the fallback's textarea takes the focus while selected.
    const exec = vi.fn(() => {
      document.querySelector('textarea')?.focus()
      return false
    })
    Object.defineProperty(document, 'execCommand', { value: exec, configurable: true })
    const w = await mountKeys([key(1)])
    const notify = vi.spyOn(useAppStore(), 'notify')
    const m = await openMenu(w, 1)
    ;(m.get('[data-testid=key-copy]').element as HTMLElement).focus()
    await m.get('[data-testid=key-copy]').trigger('click')
    await flushPromises()
    expect(exec).toHaveBeenCalledWith('copy')
    expect(notify).toHaveBeenCalledWith('error', 'Copy failed. Choose “Show full key” and copy it by hand.')
    expect(w.get('[data-testid=key-copy]').text()).toBe('Copy full key')
    // The menu keeps the keyboard focus on the item (the fallback's textarea does not take it away).
    expect(menu(w, 1).exists()).toBe(true)
    expect(document.activeElement).toBe(w.get('[data-testid=key-copy]').element)
  })

  it('Delete stays red and still asks first; cancelling deletes nothing', async () => {
    const w = await mountKeys([key(1)])
    const m = await openMenu(w, 1)
    const del = m.get('[data-testid=key-delete]')
    expect(del.classes()).toContain('text-seal')
    await del.trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=confirm]').exists()).toBe(true)
    expect(api.remove).not.toHaveBeenCalled()
    await w.get('[data-testid=confirm-no]').trigger('click')
    expect(w.find('[data-testid=confirm]').exists()).toBe(false)
    expect(api.remove).not.toHaveBeenCalled()

    await (await openMenu(w, 1)).get('[data-testid=key-delete]').trigger('click')
    api.remove.mockResolvedValueOnce(undefined)
    api.list.mockResolvedValueOnce({ items: [], page: 1, pages: 1, total: 0 })
    await w.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    expect(api.remove).toHaveBeenCalledWith(1)
    expect(w.text()).not.toContain('k1')
  })

  it('Disable / Enable from the menu: success updates the row and the menu label; a failure keeps the row and says why', async () => {
    const w = await mountKeys([key(1)])
    api.update.mockResolvedValueOnce(key(1, 'inactive'))
    await (await openMenu(w, 1)).get('[data-testid=key-toggle]').trigger('click')
    await flushPromises()
    expect(api.update).toHaveBeenLastCalledWith(1, { status: 'inactive', ip_whitelist: [], ip_blacklist: [] })
    expect(w.text()).toContain(i18n.global.t('keys.status_inactive'))
    expect((await openMenu(w, 1)).get('[data-testid=key-toggle]').text()).toBe('Enable')
    await more(w, 1).trigger('click')

    const notify = vi.spyOn(useAppStore(), 'notify')
    // A refusal: the localized fallback (never the server's text); the row keeps what the server has.
    api.list.mockResolvedValue({ items: [key(1, 'inactive')], page: 1, pages: 1, total: 1 })
    api.update.mockRejectedValueOnce({ status: 400, reason: 'SOMETHING_NEW', message: 'boom' })
    await (await openMenu(w, 1)).get('[data-testid=key-toggle]').trigger('click')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', i18n.global.t('common.saveFailed'))
    expect(w.text()).toContain(i18n.global.t('keys.status_inactive'))
    // No answer: it may have been applied; it says to check, and the list is read again (the server's state wins).
    const reads = api.list.mock.calls.length
    api.list.mockResolvedValue({ items: [key(1, 'active')], page: 1, pages: 1, total: 1 })
    api.update.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await (await openMenu(w, 1)).get('[data-testid=key-toggle]').trigger('click')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', i18n.global.t('keys.saveUnknown'))
    expect(api.list.mock.calls.length).toBeGreaterThan(reads)
    expect(w.get('[data-testid=key-tag-active]').text()).toBe(i18n.global.t('keys.status_active'))
    expect(w.text()).not.toContain('boom')
  })

  it('no toggle for a key that is expired or out of quota; Delete is still there', async () => {
    const w = await mountKeys([key(1, 'expired')])
    const m = await openMenu(w, 1)
    expect(m.find('[data-testid=key-toggle]').exists()).toBe(false)
    expect(m.find('[data-testid=key-delete]').exists()).toBe(true)
  })

  it('keyboard and pointer: arrows move, Esc closes and returns focus, outside click closes, one menu at a time', async () => {
    const w = await mountKeys()
    const m = await openMenu(w, 1)
    const items = m.findAll('[role=menuitem]')
    await m.trigger('keydown', { key: 'ArrowDown' })
    expect(document.activeElement).toBe(items[1].element)
    await m.trigger('keydown', { key: 'End' })
    expect(document.activeElement).toBe(items[items.length - 1].element)
    await m.trigger('keydown', { key: 'ArrowDown' })
    expect(document.activeElement).toBe(items[0].element)
    await m.trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(menu(w, 1).exists()).toBe(false)
    expect(document.activeElement).toBe(more(w, 1).element)

    await openMenu(w, 1)
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(menu(w, 1).exists()).toBe(false)

    await openMenu(w, 1)
    await openMenu(w, 2)
    expect(menu(w, 1).exists()).toBe(false)
    expect(menu(w, 2).exists()).toBe(true)
    expect(more(w, 1).attributes('aria-expanded')).toBe('false')
  })

  it('a new key opens Connect and is not revealed', async () => {
    const w = await mountKeys([])
    const created = key(30)
    api.create.mockResolvedValueOnce(created)
    api.list.mockResolvedValueOnce({ items: [created], page: 1, pages: 1, total: 1 })
    await w.findAll('button').find((b) => b.text().includes('New key'))!.trigger('click')
    await flushPromises()
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalled()
    expect(w.get('[data-testid=key-connect-30]').attributes('aria-expanded')).toBe('true')
    expect(w.findComponent({ name: 'ConnectPanel' }).props('apiKey')).toBe(FULL(30))
    expect(w.find('[data-testid=key-full]').exists()).toBe(false)
    expect(w.get('[data-testid=key-masked]').text()).not.toContain(FULL(30))
  })

  it('a list reload keeps the full key shown for that key', async () => {
    const w = await mountKeys([key(1)])
    await (await openMenu(w, 1)).get('[data-testid=key-reveal]').trigger('click')
    api.list.mockResolvedValueOnce({ items: [key(1)], page: 1, pages: 1, total: 1 })
    w.findComponent({ name: 'Pager' }).vm.$emit('go', 1)
    await flushPromises()
    expect(w.get('[data-testid=key-full]').text()).toBe(FULL(1))
  })

  it('has Chinese texts', async () => {
    const w = await mountKeys([key(1)], 'zh')
    expect(w.get('[data-testid=key-connect-1]').text()).toBe('接入')
    const m = await openMenu(w, 1)
    expect(m.findAll('[role=menuitem]').map((b) => b.text())).toEqual(['显示完整 Key', '复制完整 Key', '停用', '删除'])
    await m.get('[data-testid=key-reveal]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=key-full-note]').text()).toBe('只在查询用量或把 Key 转给别人时需要。接入 Claude Code 请用「接入」。')
  })
})

describe('KeysView: a shown full key is forgotten when its row leaves the page', () => {
  it('another page forgets it; coming back shows the masked key', async () => {
    const w = await mountKeys([key(1)])
    await (await openMenu(w, 1)).get('[data-testid=key-reveal]').trigger('click')
    expect(w.find('[data-testid=key-full]').exists()).toBe(true)
    api.list.mockResolvedValueOnce({ items: [key(2)], page: 2, pages: 2, total: 2 })
    w.findComponent({ name: 'Pager' }).vm.$emit('go', 2)
    await flushPromises()
    expect(w.find('[data-testid=key-full]').exists()).toBe(false)
    api.list.mockResolvedValueOnce({ items: [key(1)], page: 1, pages: 2, total: 2 })
    w.findComponent({ name: 'Pager' }).vm.$emit('go', 1)
    await flushPromises()
    expect(w.find('[data-testid=key-full]').exists()).toBe(false)
    expect(w.get('[data-testid=key-masked]').text()).not.toBe(FULL(1))
  })

  it('a failed page change keeps it (the row is still there)', async () => {
    const w = await mountKeys([key(1)])
    await (await openMenu(w, 1)).get('[data-testid=key-reveal]').trigger('click')
    api.list.mockRejectedValueOnce({ status: 500, message: 'boom' })
    w.findComponent({ name: 'Pager' }).vm.$emit('go', 2)
    await flushPromises()
    expect(w.get('[data-testid=key-full]').text()).toBe(FULL(1))
  })

  it('deleting a shown key forgets it, even when the reload after the delete fails', async () => {
    const w = await mountKeys([key(1), key(2)])
    await (await openMenu(w, 1)).get('[data-testid=key-reveal]').trigger('click')
    await (await openMenu(w, 1)).get('[data-testid=key-delete]').trigger('click')
    api.remove.mockResolvedValueOnce(undefined)
    api.list.mockRejectedValueOnce({ status: 500, message: 'boom' })
    await w.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    const vm = w.vm as unknown as { revealed: Set<number> }
    expect([...vm.revealed]).toEqual([])
    expect(w.text()).not.toContain('k1')
  })
})
