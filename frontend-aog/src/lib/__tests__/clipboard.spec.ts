import { afterEach, describe, expect, it, vi } from 'vitest'
import { copyText } from '../clipboard'

describe('copyText', () => {
  afterEach(() => {
    document.body.innerHTML = ''
    vi.restoreAllMocks()
  })

  function focusedButton(): HTMLButtonElement {
    const b = document.createElement('button')
    document.body.appendChild(b)
    b.focus()
    return b
  }

  it('uses the Clipboard API when it works', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const b = focusedButton()
    expect(await copyText('sk-1')).toBe(true)
    expect(writeText).toHaveBeenCalledWith('sk-1')
    expect(document.activeElement).toBe(b)
  })

  for (const works of [true, false]) {
    it(`fallback (${works ? 'works' : 'fails'}): copies the text and gives the focus back`, async () => {
      Object.defineProperty(navigator, 'clipboard', { value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) }, configurable: true })
      let selected = ''
      const exec = vi.fn(() => {
        const area = document.querySelector('textarea')
        selected = area?.value ?? ''
        // Browsers move the focus into the selected textarea (jsdom's select() does not): do it here.
        area?.focus()
        expect(document.activeElement).toBe(area)
        return works
      })
      Object.defineProperty(document, 'execCommand', { value: exec, configurable: true })
      const b = focusedButton()
      expect(await copyText('sk-2')).toBe(works)
      expect(exec).toHaveBeenCalledWith('copy')
      expect(selected).toBe('sk-2')
      expect(document.querySelector('textarea')).toBeNull()
      expect(document.activeElement).toBe(b)
    })
  }
})
