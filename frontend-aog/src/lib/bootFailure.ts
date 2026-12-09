/**
 * Shown instead of the app when no language file loaded at first paint and the one automatic reload is used up
 * (or not allowed). Built-in text in both languages, because the message tables are what failed; the retry runs in
 * this document, so state held only here (an OAuth handoff) is kept.
 */
export function showBootFailure(root: HTMLElement, retry: () => Promise<boolean>): void {
  root.replaceChildren()
  const box = document.createElement('div')
  box.setAttribute('role', 'alert')
  box.dataset.testid = 'boot-failure'
  box.style.cssText = 'max-width:28rem;margin:4rem auto;padding:0 1.25rem;font:14px/1.6 system-ui,sans-serif'
  const lines = [
    ['zh-CN', '页面文字没能加载。请检查网络后重试。'],
    ['en', 'The page text did not load. Check your connection and try again.']
  ]
  for (const [lang, text] of lines) {
    const p = document.createElement('p')
    p.lang = lang
    p.textContent = text
    box.append(p)
  }
  const button = document.createElement('button')
  button.type = 'button'
  button.textContent = '重试 / Retry'
  button.className = 'btn btn-primary'
  button.style.marginTop = '1rem'
  button.addEventListener('click', async () => {
    button.disabled = true
    const ok = await retry().catch(() => false)
    if (!ok) button.disabled = false
  })
  box.append(button)
  root.append(box)
}
