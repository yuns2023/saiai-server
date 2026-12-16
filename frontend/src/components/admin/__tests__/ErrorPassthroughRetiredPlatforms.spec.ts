import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const api = vi.hoisted(() => ({ list: vi.fn(), create: vi.fn(), update: vi.fn(), delete: vi.fn(), toggleEnabled: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { errorPassthrough: api } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn() }) }))
vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key })
}))

import ErrorPassthroughRulesModal from '../ErrorPassthroughRulesModal.vue'

const BaseDialogStub = defineComponent({ props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' })
const ConfirmDialogStub = defineComponent({
  props: ['show', 'title'],
  emits: ['confirm', 'cancel'],
  template: '<div v-if="show" class="confirm" :data-title="title"><button type="button" class="confirm-ok" @click="$emit(\'confirm\')" /><button type="button" class="confirm-cancel" @click="$emit(\'cancel\')" /></div>'
})

const rule = (platforms: string[]) => ({
  id: 7,
  name: 'legacy gemini rule',
  enabled: true,
  priority: 1,
  error_codes: [429],
  keywords: [],
  match_mode: 'any',
  platforms,
  passthrough_code: true,
  response_code: null,
  passthrough_body: true,
  custom_message: null,
  skip_monitoring: false,
  description: null,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z'
})

async function openEdit(platforms: string[]) {
  api.list.mockResolvedValue([rule(platforms)])
  const w = mount(ErrorPassthroughRulesModal, {
    props: { show: false },
    global: { stubs: { BaseDialog: BaseDialogStub, ConfirmDialog: ConfirmDialogStub, Icon: true } }
  })
  // Rules load when the dialog opens.
  await w.setProps({ show: true })
  await flushPromises()
  const editButton = w.findAll('button').find((b) => b.attributes('title') === 'common.edit')
  expect(editButton).toBeDefined()
  await editButton!.trigger('click')
  await flushPromises()
  return w
}

async function save(w: Awaited<ReturnType<typeof openEdit>>) {
  await w.get('form').trigger('submit.prevent')
  await flushPromises()
  expect(api.update).toHaveBeenCalledTimes(1)
  return api.update.mock.calls[0][1].platforms as string[]
}

const checkboxValues = (w: Awaited<ReturnType<typeof openEdit>>) =>
  w.findAll('input[type="checkbox"]').map((c) => (c.element as HTMLInputElement).value).filter((v) => v !== 'on')

describe('error passthrough rules with retired platforms', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    api.update.mockResolvedValue({})
  })

  it('offers only supported platforms as checkboxes', async () => {
    const w = await openEdit([])
    expect(checkboxValues(w)).toEqual(['anthropic', 'openai'])
  })

  it('a retired-only rule is saved with its stored platforms, never as an empty (= all platforms) list', async () => {
    const w = await openEdit(['gemini'])
    // Shown read-only.
    expect(w.get('[data-testid="retired-platforms"]').text()).toContain('gemini')
    expect(await save(w)).toEqual(['gemini'])
  })

  it('keeps retired values next to supported ones the admin changes', async () => {
    const w = await openEdit(['anthropic', 'gemini'])
    const anthropic = w.findAll('input[type="checkbox"]').find((c) => (c.element as HTMLInputElement).value === 'anthropic')!
    await anthropic.setValue(false)
    expect(await save(w)).toEqual(['gemini'])
  })

  it('drops a retired value only when the admin removes it explicitly', async () => {
    const w = await openEdit(['openai', 'antigravity'])
    await w.get('[data-testid="remove-retired-platform-antigravity"]').trigger('click')
    expect(w.find('[data-testid="retired-platforms"]').exists()).toBe(false)
    expect(await save(w)).toEqual(['openai'])
  })

  describe('widening a platform-limited rule to all platforms', () => {
    const allPlatformsConfirm = (w: Awaited<ReturnType<typeof openEdit>>) =>
      w.find('.confirm[data-title="admin.errorPassthrough.allPlatformsConfirmTitle"]')

    async function clearAll(w: Awaited<ReturnType<typeof openEdit>>) {
      await w.get('[data-testid="remove-retired-platform-gemini"]').trigger('click')
      const anthropic = w.findAll('input[type="checkbox"]').find((c) => (c.element as HTMLInputElement).value === 'anthropic')!
      await anthropic.setValue(false)
      await w.get('form').trigger('submit.prevent')
      await flushPromises()
    }

    it('asks first; cancelling does not save', async () => {
      const w = await openEdit(['anthropic', 'gemini'])
      await clearAll(w)
      expect(allPlatformsConfirm(w).exists()).toBe(true)
      expect(api.update).not.toHaveBeenCalled()
      await allPlatformsConfirm(w).get('.confirm-cancel').trigger('click')
      await flushPromises()
      expect(allPlatformsConfirm(w).exists()).toBe(false)
      expect(api.update).not.toHaveBeenCalled()
    })

    it('confirming saves the empty list', async () => {
      const w = await openEdit(['anthropic', 'gemini'])
      await clearAll(w)
      await allPlatformsConfirm(w).get('.confirm-ok').trigger('click')
      await flushPromises()
      expect(api.update).toHaveBeenCalledTimes(1)
      expect(api.update.mock.calls[0][1].platforms).toEqual([])
    })

    it('a rule that was already for all platforms saves without asking', async () => {
      const w = await openEdit([])
      await w.get('form').trigger('submit.prevent')
      await flushPromises()
      expect(allPlatformsConfirm(w).exists()).toBe(false)
      expect(api.update).toHaveBeenCalledTimes(1)
    })
  })
})
