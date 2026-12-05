import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { i18n } from '@/i18n'
import ConfirmDialog from '../ConfirmDialog.vue'

describe('ConfirmDialog', () => {
  it('confirmDisabled turns off only the confirm button; without it (every existing caller) both work', async () => {
    const w = mount(ConfirmDialog, { props: { open: false, title: 'T', confirmLabel: 'OK' }, global: { plugins: [i18n] } })
    const [cancel, ok] = w.findAll('button')
    expect((ok.element as HTMLButtonElement).disabled).toBe(false)
    await w.setProps({ confirmDisabled: true })
    expect((ok.element as HTMLButtonElement).disabled).toBe(true)
    expect((cancel.element as HTMLButtonElement).disabled).toBe(false)
    await w.setProps({ confirmDisabled: false, busy: true })
    expect((ok.element as HTMLButtonElement).disabled).toBe(true)
    expect((cancel.element as HTMLButtonElement).disabled).toBe(true)
  })
})
