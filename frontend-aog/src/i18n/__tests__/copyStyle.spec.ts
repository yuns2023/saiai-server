import { describe, expect, it } from 'vitest'
import zh from '../locales/zh'
import en from '../locales/en'
import { ADMIN_CONTACT_KEYS } from '@/lib/contact'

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

/**
 * One term per concept (docs/AOG_COPY_STYLE.md, glossary). Each pattern is a synonym that once sat next to the
 * chosen term; reintroducing it fails here. Matched against visibleText() (below).
 */
const GLOSSARY_ZH: { pattern: RegExp; use: string }[] = [
  { pattern: /冲正/, use: '扣回' },
  { pattern: /报价/, use: '号主定价（使用者页面）/ 卖价（号主页面）' },
  { pattern: /调用/, use: '请求' },
  { pattern: /接单/, use: '接新请求' },
  { pattern: /稳定币/, use: 'USDT' },
  { pattern: /安装码/, use: '安装命令' },
  { pattern: /成交倍率/, use: '成交价' },
  { pattern: /价格倍率/, use: '最高价 / 号主定价' },
  { pattern: /模型倍数/, use: '模型倍率' },
  { pattern: /转卖倍数/, use: '转卖价' },
  { pattern: /官方标价/, use: '官方价' },
  { pattern: /额度上限/, use: '总额度' },
  { pattern: /额度窗口/, use: '额度' },
  { pattern: /实扣|实际扣费/, use: '扣费' },
  { pattern: /出错了/, use: '说清结果和下一步（没有成功，请再试一次）' },
  { pattern: /——/, use: '逗号或句号，不用破折号连接句子' }
]
const GLOSSARY_EN: { pattern: RegExp; use: string }[] = [
  { pattern: /\bdeal price\b/i, use: 'matched price' },
  { pattern: /\bmodel (rate|multiple)\b/i, use: 'model multiplier' },
  { pattern: /\bresale multiple\b/i, use: 'resale price' },
  { pattern: /\bcaps?\b/i, use: 'max price / spending limit / limit' },
  { pattern: /\bcalls?\b/i, use: 'request' },
  { pattern: /\binstall code\b/i, use: 'install command' },
  { pattern: /\btwo-factor\b/i, use: 'two-step verification' },
  { pattern: /\bstablecoin/i, use: 'USDT' },
  { pattern: /\blist prices?\b/i, use: 'official price (owner and max prices) / standard price (computed base)' },
  { pattern: /\bpayouts?\b/i, use: 'withdrawal / withdraw' },
  { pattern: /\bsomething went wrong\b/i, use: 'say the result and the next step ("That did not work; try again.")' },
  { pattern: /—/, use: 'a comma, semicolon or colon, never a dash between clauses' },
  { pattern: /\s–\s/, use: 'a comma or colon between clauses; ranges take an unspaced en dash ("{min}–{max}")' }
]
/** Accounts take requests, not orders (an order is a top-up). */
const OWNER_NAMESPACES = ['hosted.', 'market.', 'earnings.', 'payouts.', 'onboard.']

/**
 * "Contact the administrator" with no way to do it is a dead end: the message states the cause and the view adds
 * <CommunityLink kind="admin" /> (Telegram group, else the site contact). Only the link's own fallbacks may say it.
 */
const CONTACT_ZH = /联系(站点)?(管理员|客服)/
const CONTACT_EN = /\bcontact (the |an |our )?(site )?(administrator|admin|support)\b|\bcontact support\b/i
const CONTACT_FALLBACKS = ['community.adminContact', 'community.adminNoLink', 'community.correlationContact', 'community.correlationNoLink']

/**
 * Copies the reviews found (the same sentence under two keys, or a line restating its label) were merged or
 * removed; each path here must stay gone. Callers use the key named after the arrow.
 */
const REMOVED: Record<string, string> = {
  'overview.recentHint': 'charge.rowHint',
  'usage.lead': 'charge.rowHint',
  'keys.resale.groupUnsupported': 'keys.resale.errors.KEY_RESALE_GROUP_UNSUPPORTED',
  'keys.market.cap_belowMin': 'keys.market.errors.MARKET_CAP_BELOW_MIN',
  'keys.market.planRange': 'keys.market.askGroupRate',
  'purchase.overBalance': 'purchase.err_balance',
  'crypto.noteChain': 'crypto.warnBody',
  'hosted.historyLead': '(the section title says it)',
  'market.selfUseHint': '(the pressed 自用 says it)',
  'onboard.apps.pendingNote': '(the 待审核 tag says it)',
  'onboard.correlation': 'community.correlation',
  'market.reason_protection_invalid': 'market.reason_settings',
  'market.reason_unlimited_devices': 'market.reason_settings',
  'market.reason_max_sessions_enabled': 'market.reason_settings',
  'market.reason_not_setup_token': 'market.reason_settings',
  'market.reason_not_carpool': 'market.reason_settings',
  'market.sharedHint': 'hosted.rulesShareFixed',
  'market.sharedAskHint': 'hosted.rulesShare',
  'market.askThenShare': '(the disabled 共享 next to the empty price says it)',
  'payouts.feeNote': 'payouts.lead',
  'payouts.solanaNote': 'payouts.solanaNoteShort',
  'payouts.quotaDay': '(finished requests say nothing about quota days)',
  'payouts.quotaLater': '(no daily quota any more)',
  'payouts.limits': '(no daily cap any more; payouts.lead names the minimum only)',
  'payouts.amount_aboveMax': '(no maximum any more)',
  'payouts.errors.OWNER_PAYOUT_ABOVE_MAXIMUM': '(no maximum any more)',
  'payouts.errors.OWNER_PAYOUT_DAILY_CAP': '(no daily cap any more)',
  'onboard.apps.approvedNote': '(the 已通过 tag says it)',
  'onboard.step4': '(the 提交 button needs no step)',
  'earnings.frozenPart': '(hold state lives in the summary and the ledger)',
  'earnings.availablePart': '(hold state lives in the summary and the ledger)',
  'market.askShort': '(the tier name says it; the price is in the share dialog)',
  'market.askPrice': 'market.askRange',
  'market.askPriceNoRange': 'market.askRangeUnknown',
  'market.ask_decimals': 'market.ask_grid',
  'market.confirmAsk': 'market.askEquals',
  'payouts.addressUnconfirmed': 'payouts.addressCheckAbsent'
}

/**
 * The words a reader sees: `{placeholders}` become a plain token ("{cap}" is a value, not the word), and URLs,
 * `code` spans and model ids (claude-…, gpt-…) are dropped, so "https://x/cap" or "claude-cap-1" never match.
 * Patterns then match whole words only (\b…\b): "capacity" and "recall" are not "cap" and "call".
 */
const visibleText = (text: string) =>
  text
    .replace(/\{[^}]*\}/g, 'X')
    .replace(/https?:\/\/\S+/g, ' ')
    .replace(/`[^`]*`/g, ' ')
    .replace(/\b(?:claude|gpt|gemini|o\d)-[\w.*-]+/gi, ' ')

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

  for (const [name, tree, rules] of [['zh', zh, GLOSSARY_ZH], ['en', en, GLOSSARY_EN]] as const) {
    it(`${name} uses one term per concept (glossary)`, () => {
      const hits = messages(tree).flatMap(([path, text]) =>
        rules.filter((r) => r.pattern.test(visibleText(text))).map((r) => `${path}: ${r.pattern} → ${r.use}`)
      )
      expect(hits).toEqual([])
    })
  }

  it('owner pages say requests, not orders', () => {
    const hits = messages(en).filter(([path, text]) => OWNER_NAMESPACES.some((ns) => path.startsWith(ns)) && /\borders\b/i.test(text))
    expect(hits).toEqual([])
  })

  it('never says "contact the administrator" without a channel', () => {
    const hits = [
      ...messages(zh).filter(([p, text]) => !CONTACT_FALLBACKS.includes(p) && CONTACT_ZH.test(text)),
      ...messages(en).filter(([p, text]) => !CONTACT_FALLBACKS.includes(p) && CONTACT_EN.test(text))
    ]
    expect(hits).toEqual([])
  })

  it('every admin-only message exists in both languages and leaves the contact to the link', () => {
    const zhAll = new Map(messages(zh))
    const enAll = new Map(messages(en))
    for (const key of ADMIN_CONTACT_KEYS) {
      expect(zhAll.get(key), key).toBeTypeOf('string')
      expect(enAll.get(key), key).toBeTypeOf('string')
      expect(zhAll.get(key), key).not.toMatch(/管理员|客服/)
      expect(enAll.get(key), key).not.toMatch(/administrator|support/i)
    }
  })

  it('merged copies and lines that restated their label stay removed', () => {
    const paths = new Set([...messages(zh), ...messages(en)].map(([p]) => p))
    for (const [gone, instead] of Object.entries(REMOVED)) {
      expect(paths.has(gone), `${gone} (use ${instead})`).toBe(false)
      if (!instead.startsWith('(')) expect(paths.has(instead), instead).toBe(true)
    }
  })

  it('the glossary and contact checks catch what they are meant to catch', () => {
    const zhHit = (text: string) => GLOSSARY_ZH.some((r) => r.pattern.test(visibleText(text)))
    const enHit = (text: string) => GLOSSARY_EN.some((r) => r.pattern.test(visibleText(text)))
    for (const bad of ['期间管理员可能因异常冲正', '最高报价', '最近调用', '当前不接单', '稳定币付款', '生成安装码', '模型倍数', '转卖倍数', '额度上限（USD）', '实扣', '刷新失败——当前是']) {
      expect(zhHit(bad), bad).toBe(true)
    }
    for (const ok of ['扣回', '号主定价：官方价的 {min}–{max}', '最近请求', '当前不接新请求', 'USDT 付款', '安装命令', '模型倍率', '转卖价', '总额度（USD）', '扣费', '单笔 {min} – {max}']) {
      expect(zhHit(ok), ok).toBe(false)
    }
    for (const bad of ['Deal price', 'Model rate', 'Resale multiple', "your key's price cap", 'Spending cap (USD)', 'Cap reached', 'recent calls', 'no install code', 'Two-factor sign-in', 'Stablecoin deposits', '14% of list price', 'Request payout', 'Something went wrong.', 'Refresh failed — data from {time}.', 'Checked – clear it']) {
      expect(enHit(bad), bad).toBe(true)
    }
    for (const ok of ['Matched price', 'Model multiplier', 'Resale price', 'max price', 'Spending limit (USD)', 'Limit reached', 'recent requests', 'install command', 'Two-step verification', 'USDT deposits', '14% of the official price', 'Withdraw', 'That did not work; try again.', 'Each withdrawal is {min} to {max}', '{min}–{max} per order', 'limited to {cap} per UTC day', 'No free slot / crowded (capacity)', 'recall the plans', 'Pick a plan', 'See https://example.com/cap/calls', 'Use `cap` in code', 'claude-cap-1 and gpt-call-2 models']) {
      expect(enHit(ok), ok).toBe(false)
    }
    expect(CONTACT_ZH.test('请联系管理员。')).toBe(true)
    expect(CONTACT_ZH.test('请联系客服核对')).toBe(true)
    expect(CONTACT_ZH.test('到 {group}找管理员。')).toBe(false)
    expect(CONTACT_EN.test('Contact the administrator.')).toBe(true)
    expect(CONTACT_EN.test('Try again later or contact support.')).toBe(true)
    expect(CONTACT_EN.test('Ask an administrator in our {group}.')).toBe(false)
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
