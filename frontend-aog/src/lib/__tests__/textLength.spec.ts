import { describe, expect, it } from 'vitest'
import { codePointLength, KEY_NAME_MAX, USERNAME_MAX } from '../textLength'

describe('codePointLength', () => {
  it('counts characters as the server does (code points, not UTF-16 units or bytes)', () => {
    expect(codePointLength('')).toBe(0)
    expect(codePointLength('abc')).toBe(3)
    expect(codePointLength('中'.repeat(34))).toBe(34) // 102 bytes: used to be a 500
    expect(codePointLength('😀')).toBe(1) // 2 UTF-16 units
    expect('😀'.repeat(51).length).toBe(102)
    expect(codePointLength('😀'.repeat(51))).toBe(51)
    expect(codePointLength('𠀀a')).toBe(2) // a CJK character outside the BMP
    expect(KEY_NAME_MAX).toBe(100)
    expect(USERNAME_MAX).toBe(100)
  })
})
