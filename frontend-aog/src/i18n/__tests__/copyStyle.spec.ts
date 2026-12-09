import { describe, expect, it } from 'vitest'
import zh from '../locales/zh'
import en from '../locales/en'

/**
 * Copy style gate (docs/AOG_COPY_STYLE.md): user-facing text states facts
 * plainly. These words and sentence shapes read as generated marketing copy,
 * so a message that uses one fails CI. Rewrite the sentence; do not add an
 * exception here without changing the style guide.
 */
const BANNED: { pattern: RegExp; why: string }[] = [
  { pattern: /\bseamless(ly)?\b/i, why: 'say what actually happens' },
  { pattern: /\beffortless(ly)?\b/i, why: 'say how many steps it takes' },
  { pattern: /\bunlock(s|ed|ing)?\b/i, why: 'marketing verb' },
  { pattern: /\bempower(s|ed|ing)?\b/i, why: 'marketing verb' },
  { pattern: /\belevate(s|d)?\b/i, why: 'marketing verb' },
  { pattern: /\bsupercharge(s|d)?\b/i, why: 'marketing verb' },
  { pattern: /\bunleash(es|ed)?\b/i, why: 'marketing verb' },
  { pattern: /\bgame[- ]?changer\b/i, why: 'unprovable claim' },
  { pattern: /\bcutting[- ]edge\b/i, why: 'unprovable claim' },
  { pattern: /\brevolutionar(y|ize)\b/i, why: 'unprovable claim' },
  { pattern: /\bone[- ]stop\b/i, why: 'say what is included' },
  { pattern: /\bhassle[- ]free\b/i, why: 'say how many steps it takes' },
  { pattern: /\bnot (just|only)\b.*?\bbut\b/i, why: '"not just X but Y" framing' },
  { pattern: /(?<![#])!(?!=)/, why: 'no exclamation marks ("#!" and "!=" are allowed)' },
  { pattern: /无缝/, why: '写清实际发生什么' },
  { pattern: /一站式/, why: '写清包含什么' },
  { pattern: /赋能/, why: '营销词' },
  { pattern: /极致/, why: '无法证明的说法' },
  { pattern: /颠覆/, why: '无法证明的说法' },
  { pattern: /助力/, why: '营销词' },
  { pattern: /打造/, why: '营销词' },
  { pattern: /全方位/, why: '写清包含什么' },
  { pattern: /轻松搞定/, why: '写清需要几步' },
  { pattern: /不是[^。；！？]*而是/, why: '“不是…而是”句式' },
  { pattern: /！/, why: '不用感叹号' }
]

/** Every message in a locale tree with its path ("landing.sub"). */
function messages(tree: object, prefix = ''): [string, string][] {
  return Object.entries(tree).flatMap(([k, v]) =>
    v && typeof v === 'object' ? messages(v, `${prefix}${k}.`) : typeof v === 'string' ? [[`${prefix}${k}`, v] as [string, string]] : []
  )
}

describe('copy style', () => {
  for (const [name, tree] of [['en', en], ['zh', zh]] as const) {
    it(`${name} uses none of the banned words or shapes`, () => {
      const hits = messages(tree).flatMap(([path, text]) =>
        BANNED.filter((b) => b.pattern.test(text)).map((b) => `${path}: ${b.pattern} (${b.why})`)
      )
      expect(hits).toEqual([])
    })
  }

  // Rule 7: the key's 最高价 limits the owner price accepted, not the amount paid.
  it('never calls the max price the most you pay', () => {
    const hits = [...messages(en), ...messages(zh)].filter(([, text]) =>
      /最多愿意付|愿意付的价格|最多付|the most you (will |would )?pay|most you are willing to pay/i.test(text)
    )
    expect(hits).toEqual([])
  })

  it('catches the shapes it is meant to catch', () => {
    const hit = (text: string) => BANNED.some((b) => b.pattern.test(text))
    for (const bad of ['A seamless setup', 'Unlock Claude', 'Not just cheaper, but faster', 'Not just 2.5× cheaper, but faster', 'Done!', '无缝接入', '这不是代理，而是官方接口', '一站式平台', '马上开始！']) {
      expect(hit(bad), bad).toBe(true)
    }
    for (const ok of ['Set up with one command', 'Prompts passed through as-is, nothing injected', '一行命令接入', '不是你的号也能用', 'Not available', 'Open /help/#!setup', 'when a != b', 'Costs {amount}.']) {
      expect(hit(ok), ok).toBe(false)
    }
  })
})
