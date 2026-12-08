/**
 * Length limits the server counts in characters (Unicode code points), like the VARCHAR(100) columns behind
 * them. String.length and the native maxlength count UTF-16 units, so an emoji or a rare CJK character
 * outside the BMP would count twice there.
 */

/** api_keys.name (backend MaxAPIKeyNameRunes). */
export const KEY_NAME_MAX = 100
/** users.username (backend MaxUsernameRunes). */
export const USERNAME_MAX = 100

/** Characters as the server counts them (code points). */
export function codePointLength(s: string): number {
  let n = 0
  for (const _ of s) n++
  return n
}
