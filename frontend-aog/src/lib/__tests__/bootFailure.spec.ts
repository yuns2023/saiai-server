/** First paint with no language file: built-in bilingual text and a retry that works in the same document. */
import { describe, expect, it, vi } from 'vitest'
import { showBootFailure } from '../bootFailure'

describe('showBootFailure', () => {
  it('shows both languages and a retry; a failed retry leaves it usable, a successful one hands over', async () => {
    const root = document.createElement('div')
    root.innerHTML = '<span>old</span>'
    let ok = false
    const retry = vi.fn(async () => ok)
    showBootFailure(root, retry)
    const box = root.querySelector('[data-testid=boot-failure]')!
    expect(box.getAttribute('role')).toBe('alert')
    expect(root.textContent).toContain('页面文字没能加载')
    expect(root.textContent).toContain('The page text did not load')
    expect(root.textContent).not.toContain('old')
    const button = root.querySelector('button')!
    button.click()
    await vi.waitFor(() => expect(retry).toHaveBeenCalledTimes(1))
    await vi.waitFor(() => expect(button.disabled).toBe(false))
    ok = true
    button.click()
    await vi.waitFor(() => expect(retry).toHaveBeenCalledTimes(2))
    expect(button.disabled).toBe(true)
  })
})
