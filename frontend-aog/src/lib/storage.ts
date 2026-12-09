/**
 * localStorage that never throws: storage can be switched off or full (some private modes, strict policies). A
 * failed read is "nothing stored" and the caller uses its default; a failed write is skipped and the page state
 * still changes (it is simply not remembered).
 */
export function readStored(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

export function writeStored(key: string, value: string): void {
  try {
    localStorage.setItem(key, value)
  } catch {
    // not remembered
  }
}

export function removeStored(key: string): void {
  try {
    localStorage.removeItem(key)
  } catch {
    // nothing to remove
  }
}
