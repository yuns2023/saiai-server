/**
 * Copies text: the Clipboard API, else (insecure context) a hidden textarea and execCommand.
 * Resolves false when neither worked. Same steps as CopyButton, except that the fallback gives the
 * keyboard focus back to where it was (e.g. the menu item that asked for the copy).
 */
export async function copyText(value: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(value)
    return true
  } catch {
    const before = document.activeElement instanceof HTMLElement ? document.activeElement : null
    const area = document.createElement('textarea')
    area.value = value
    area.setAttribute('readonly', '')
    area.style.position = 'fixed'
    area.style.opacity = '0'
    document.body.appendChild(area)
    try {
      area.select()
      return document.execCommand('copy')
    } catch {
      return false
    } finally {
      area.remove()
      if (before?.isConnected) before.focus()
    }
  }
}
