/**
 * Contrast of the colour tokens in main.css, computed from the file itself (WCAG 2.x relative luminance), so a
 * later palette tweak cannot quietly drop below the audit fixes: tertiary text 4.5:1 on every light ground it sits
 * on (P2-3), field and outlined-control boundaries 3:1 (P2-1), badge text on seal 4.5:1 in both themes (P2-4).
 * Also: native controls follow the app theme (P2-14), and reduced motion stills the skeleton (P2-6).
 */
import { afterEach, describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { applyTheme } from '@/stores/app'

const css = readFileSync(resolve(__dirname, '../main.css'), 'utf8')

function block(selector: string): Record<string, string> {
  const start = css.indexOf(`${selector} {`)
  expect(start, selector).toBeGreaterThanOrEqual(0)
  const body = css.slice(start, css.indexOf('}', start))
  const out: Record<string, string> = {}
  for (const m of body.matchAll(/--([a-z0-9-]+):\s*(#[0-9a-f]{6})/gi)) out[m[1]] = m[2].toLowerCase()
  return out
}

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

function ratio(a: string, b: string): number {
  const [x, y] = [luminance(a), luminance(b)]
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05)
}

const light = block(':root')
const dark = block('.dark')

describe('colour tokens', () => {
  it('the ratio helper matches known values', () => {
    expect(ratio('#000000', '#ffffff')).toBeCloseTo(21, 5)
    // The audit's figure for the old tertiary on the rail.
    expect(ratio('#66708a', '#f1f3f7')).toBeCloseTo(4.45, 2)
  })

  it('--ink-3 clears 4.5:1 on paper, shell and every wash in both themes', () => {
    for (const [name, t] of [['light', light], ['dark', dark]] as const) {
      for (const ground of ['paper', 'shell', 'rule-soft', 'blue-wash', 'seal-wash', 'ok-wash', 'warn-wash']) {
        expect(ratio(t['ink-3'], t[ground]), `${name} ink-3 on ${ground}`).toBeGreaterThanOrEqual(4.5)
      }
    }
    expect(light['ink-3']).toBe('#5a647e')
  })

  it('--field-line (field and outlined-control boundaries) is 3:1 on paper in both themes; --rule stays a hairline', () => {
    expect(ratio(light['field-line'], light.paper)).toBeGreaterThanOrEqual(3)
    expect(ratio(dark['field-line'], dark.paper)).toBeGreaterThanOrEqual(3)
    expect(css).toMatch(/\.field \{[^}]*border: 1px solid var\(--field-line\)/)
    expect(css).toMatch(/\.btn-line \{[^}]*border-color: var\(--field-line\)/)
    expect(light.rule).toBe('#d9dee7')
  })

  it('badge text (--paper) on --seal is 4.5:1 in both themes', () => {
    expect(ratio(light.paper, light.seal)).toBeGreaterThanOrEqual(4.5)
    expect(ratio(dark.paper, dark.seal)).toBeGreaterThanOrEqual(4.5)
  })

  it('select.field chevron stroke clears 3:1 non-text contrast on --paper in both themes', () => {
    const lightChevron = css.match(/(?:^|\n)\s*select\.field \{[^}]*stroke='%23([0-9a-f]{6})'/i)
    const darkChevron = css.match(/\.dark select\.field \{[^}]*stroke='%23([0-9a-f]{6})'/i)
    expect(lightChevron, 'select.field stroke hex').not.toBeNull()
    expect(darkChevron, '.dark select.field stroke hex').not.toBeNull()
    expect(ratio(`#${lightChevron![1].toLowerCase()}`, light.paper)).toBeGreaterThanOrEqual(3)
    expect(ratio(`#${darkChevron![1].toLowerCase()}`, dark.paper)).toBeGreaterThanOrEqual(3)
  })

  it('native controls follow the app theme in CSS: light on :root, dark under .dark', () => {
    expect(css).toMatch(/:root \{[^}]*color-scheme: light;/)
    expect(css).toMatch(/\.dark \{[^}]*color-scheme: dark;/)
  })

  it('reduced motion: the skeleton stands still instead of flickering', () => {
    const media = css.slice(css.indexOf('@media (prefers-reduced-motion: reduce)'))
    expect(media).toMatch(/\.skeleton \{\s*animation: none !important;/)
  })

  it('touch screens: buttons and fields are at least 44 px high', () => {
    expect(css).toMatch(/@media \(pointer: coarse\) \{\s*\.btn,\s*\.field,\s*\.touch-target \{\s*min-height: 2\.75rem;/)
  })
})

describe('applyTheme', () => {
  afterEach(() => {
    localStorage.clear()
    document.documentElement.className = ''
    document.documentElement.style.colorScheme = ''
  })

  it('sets color-scheme with the theme class, whatever the OS prefers', () => {
    window.matchMedia = ((q: string) => ({ matches: q.includes('dark'), addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
    applyTheme('light')
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    expect(document.documentElement.style.colorScheme).toBe('light')
    applyTheme('dark')
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(document.documentElement.style.colorScheme).toBe('dark')
    // System + OS dark.
    applyTheme('system')
    expect(document.documentElement.style.colorScheme).toBe('dark')
  })
})
