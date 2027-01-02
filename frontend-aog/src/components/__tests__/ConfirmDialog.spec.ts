import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { i18n } from '@/i18n'
import ConfirmDialog from '../ConfirmDialog.vue'

enableAutoUnmount(afterEach)

/** Esc on a native <dialog>: the browser fires a cancelable "cancel" event. */
function pressEsc(d: Element): void {
  d.dispatchEvent(new Event('cancel', { cancelable: true }))
}

describe('ConfirmDialog', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'zh'
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
      this.open = true
    }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
      this.open = false
    }
  })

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

  it('the dismiss button says 取消 / Cancel by default and the caller\'s label when given', async () => {
    const w = mount(ConfirmDialog, { props: { open: true, title: 'T', confirmLabel: '取消提现' }, global: { plugins: [i18n] } })
    expect(w.get('[data-testid=confirm-dialog-dismiss]').text()).toBe('取消')
    i18n.global.locale.value = 'en'
    await w.vm.$nextTick()
    expect(w.get('[data-testid=confirm-dialog-dismiss]').text()).toBe('Cancel')
    i18n.global.locale.value = 'zh'
    await w.setProps({ dismissLabel: '返回' })
    expect(w.get('[data-testid=confirm-dialog-dismiss]').text()).toBe('返回')
    expect(w.get('[data-testid=confirm-dialog-confirm]').text()).toBe('取消提现')
    await w.get('[data-testid=confirm-dialog-dismiss]').trigger('click')
    await w.get('[data-testid=confirm-dialog-confirm]').trigger('click')
    expect(w.emitted('cancel')).toHaveLength(1)
    expect(w.emitted('confirm')).toHaveLength(1)
  })

  it('Esc follows the buttons: it cancels when idle and does nothing while busy (the browser never closes it itself)', async () => {
    const w = mount(ConfirmDialog, { props: { open: false, title: 'T', confirmLabel: 'OK', busy: true }, attachTo: document.body, global: { plugins: [i18n] } })
    await w.setProps({ open: true })
    const d = w.get('dialog').element as HTMLDialogElement
    const busyEvent = new Event('cancel', { cancelable: true })
    d.dispatchEvent(busyEvent)
    expect(busyEvent.defaultPrevented).toBe(true)
    expect(w.emitted('cancel')).toBeUndefined()
    expect(d.open).toBe(true)
    await w.setProps({ busy: false })
    pressEsc(d)
    expect(w.emitted('cancel')).toHaveLength(1)
  })

  it('opens through showModal when open turns true: named, cancelled by Esc, focus back on the opener when it closes', async () => {
    const opener = document.createElement('button')
    opener.textContent = '停止托管'
    document.body.appendChild(opener)
    opener.focus()
    const shown = vi.spyOn(HTMLDialogElement.prototype, 'showModal')
    const w = mount(ConfirmDialog, { props: { open: false, title: '停止托管「A」？', body: '提交后不能撤销。', confirmLabel: 'OK' }, attachTo: document.body, global: { plugins: [i18n] } })
    const d = w.get('dialog').element as HTMLDialogElement
    expect(d.open).toBe(false)
    await w.setProps({ open: true })
    expect(shown).toHaveBeenCalledTimes(1)
    expect(d.open).toBe(true)
    expect(document.getElementById(d.getAttribute('aria-labelledby') ?? '')?.textContent).toBe('停止托管「A」？')
    // Focus moves into the dialog (the browser does it on showModal; done by hand here).
    ;(w.get('[data-testid=confirm-dialog-dismiss]').element as HTMLButtonElement).focus()
    pressEsc(d)
    expect(w.emitted('cancel')).toHaveLength(1)
    await w.setProps({ open: false })
    expect(d.open).toBe(false)
    expect(document.activeElement).toBe(opener)
    shown.mockRestore()
    opener.remove()
  })

  it('is named by its title and described by its body (aria-labelledby / aria-describedby); no body, no description', async () => {
    const w = mount(ConfirmDialog, { props: { open: true, title: '停止托管「A」？', body: '提交后不能撤销。', confirmLabel: 'OK' }, attachTo: document.body, global: { plugins: [i18n] } })
    const d = w.get('dialog')
    const labelled = d.attributes('aria-labelledby') as string
    const described = d.attributes('aria-describedby') as string
    expect(document.getElementById(labelled)?.textContent).toBe('停止托管「A」？')
    expect(document.getElementById(described)?.textContent).toBe('提交后不能撤销。')
    await w.setProps({ body: undefined })
    expect(w.get('dialog').attributes('aria-describedby')).toBeUndefined()
  })

  it('two dialogs open on one page never share an id', async () => {
    const Two = defineComponent({
      setup() {
        const open = ref(true)
        return () => [
          h(ConfirmDialog, { open: open.value, title: 'First', body: 'one', confirmLabel: 'OK' }),
          h(ConfirmDialog, { open: open.value, title: 'Second', body: 'two', confirmLabel: 'OK' })
        ]
      }
    })
    const w = mount(Two, { attachTo: document.body, global: { plugins: [i18n] } })
    const [a, b] = w.findAll('dialog')
    const ids = [a.attributes('aria-labelledby'), a.attributes('aria-describedby'), b.attributes('aria-labelledby'), b.attributes('aria-describedby')]
    expect(new Set(ids).size).toBe(4)
    expect(document.getElementById(a.attributes('aria-labelledby') as string)?.textContent).toBe('First')
    expect(document.getElementById(b.attributes('aria-labelledby') as string)?.textContent).toBe('Second')
    expect(document.getElementById(b.attributes('aria-describedby') as string)?.textContent).toBe('two')
  })

  it('calls showModal on mount when initially open', () => {
    const shown = vi.spyOn(HTMLDialogElement.prototype, 'showModal')
    const w = mount(ConfirmDialog, { props: { open: true, title: 'T', confirmLabel: 'OK' }, attachTo: document.body, global: { plugins: [i18n] } })
    expect(shown).toHaveBeenCalledTimes(1)
    expect((w.get('dialog').element as HTMLDialogElement).open).toBe(true)
    shown.mockRestore()
  })
})
