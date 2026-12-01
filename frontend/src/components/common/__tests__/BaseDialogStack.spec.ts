import { describe, it, expect, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref } from 'vue'
import BaseDialog from '../BaseDialog.vue'

describe('stacked request and error dialogs', () => {
  it('closes only the error on Escape and retains the scroll lock until the list closes', async () => {
    const list = mount(BaseDialog, { props: { show: true, title: 'Requests', closeOnEscape: false, width: 'viewport', zIndex: 40 } })
    const detail = mount(BaseDialog, { props: { show: true, title: 'Error' } })
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(detail.emitted('close')).toHaveLength(1)
    expect(list.emitted('close')).toBeUndefined()
    await detail.setProps({ show: false })
    detail.unmount()
    expect(document.body.classList.contains('modal-open')).toBe(true)
    await list.setProps({ closeOnEscape: true })
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(list.emitted('close')).toHaveLength(1)
    list.unmount()
    expect(document.body.classList.contains('modal-open')).toBe(false)
  })

  it('sends Escape to the highest z-index, whatever the open order', async () => {
    const results = mount(BaseDialog, { props: { show: true, title: 'Results', zIndex: 70 } })
    const prompt = mount(BaseDialog, { props: { show: true, title: 'Prompt', zIndex: 60 } })
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(results.emitted('close')).toHaveLength(1)
    expect(prompt.emitted('close')).toBeUndefined()
    // The top one ignores Escape (busy): the key is swallowed, nothing underneath closes.
    await results.setProps({ closeOnEscape: false })
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(results.emitted('close')).toHaveLength(1)
    expect(prompt.emitted('close')).toBeUndefined()
    await results.setProps({ show: false })
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(prompt.emitted('close')).toHaveLength(1)
    results.unmount()
    prompt.unmount()
  })

  it('lets only the topmost dialog answer Escape (a prompt over a form)', async () => {
    // Same z-index: the most recently opened is on top.
    const form = mount(BaseDialog, { props: { show: true, title: 'Form' } })
    const prompt = mount(BaseDialog, { props: { show: true, title: 'Prompt' } })
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(prompt.emitted('close')).toHaveLength(1)
    expect(form.emitted('close')).toBeUndefined()
    // A busy top dialog that ignores Escape still shields the one underneath.
    await prompt.setProps({ closeOnEscape: false })
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(form.emitted('close')).toBeUndefined()
    await prompt.setProps({ show: false })
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(form.emitted('close')).toHaveLength(1)
    prompt.unmount()
    form.unmount()
  })

  it('one Escape closes exactly one dialog, even with microtasks between listeners (a real key press)', async () => {
    // Record the document keydown listeners the dialogs register, then deliver one event
    // to each of them with a microtask checkpoint in between, as the browser does for user
    // input (unlike a synchronous dispatchEvent from a test).
    const listeners: EventListener[] = []
    const original = document.addEventListener.bind(document)
    const spy = vi.spyOn(document, 'addEventListener').mockImplementation((type: string, listener: any, options?: any) => {
      if (type === 'keydown') listeners.push(listener as EventListener)
      return original(type, listener, options)
    })
    const upperOpen = ref(true)
    const formOpen = ref(true)
    // The upper dialog is mounted FIRST.
    const Host = defineComponent({
      setup: () => () => [
        h(BaseDialog, { show: upperOpen.value, title: 'Prompt', zIndex: 60, onClose: () => { upperOpen.value = false } }),
        h(BaseDialog, { show: formOpen.value, title: 'Form', zIndex: 50, onClose: () => { formOpen.value = false } })
      ]
    })
    const host = mount(Host)
    await nextTick()
    const press = new KeyboardEvent('keydown', { key: 'Escape' })
    for (const listener of [...listeners]) {
      listener(press)
      await flushPromises()
    }
    expect(upperOpen.value).toBe(false)
    expect(formOpen.value).toBe(true)
    for (const listener of [...listeners]) {
      listener(new KeyboardEvent('keydown', { key: 'Escape' }))
      await flushPromises()
    }
    expect(formOpen.value).toBe(false)
    spy.mockRestore()
    host.unmount()
  })

  it('a form with a higher-z popup closes the popup first, then the form', async () => {
    const form = mount(BaseDialog, { props: { show: true, title: 'Form', zIndex: 50 } })
    const popup = mount(BaseDialog, { props: { show: true, title: 'Popup', zIndex: 60 } })
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(popup.emitted('close')).toHaveLength(1)
    expect(form.emitted('close')).toBeUndefined()
    await popup.setProps({ show: false })
    // Reopening the form does not lift it above a popup with a higher z-index.
    await popup.setProps({ show: true })
    await form.setProps({ show: false })
    await form.setProps({ show: true })
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(popup.emitted('close')).toHaveLength(2)
    expect(form.emitted('close')).toBeUndefined()
    popup.unmount()
    form.unmount()
  })
})
