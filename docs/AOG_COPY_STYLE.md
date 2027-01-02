# ccyou.dev copy style (frontend-aog)

Applies to every user-facing string in `frontend-aog/src/i18n/locales/en.ts`
and `zh.ts`, and to English terminal errors that ccyou users see. ccyou is an
international site: write English first, then Chinese with the same facts.

## Rules

1. **State a fact the reader can check.** A number, a limit, what happens
   next. "Usage that costs $100 at the official price costs $3–$30 here",
   not "affordable".
2. **Figures come from one place.** Percentages, days and prices that are
   not in the public settings live in `src/lib/siteFacts.ts` with a comment
   naming the backend setting or group field they mirror. Messages take them
   as parameters; never type the number into a message.
3. **Say only what is live.** No feature, payout or guarantee before it
   ships (`LandingView.spec.ts` "advertises nothing that is not live yet").
4. **Short sentences, plain verbs.** One idea per sentence. Prefer "set up
   with one command" over adjectives about the setup.
5. **No marketing words or shapes.** CI fails on the list in
   `src/i18n/__tests__/copyStyle.spec.ts`: seamless, effortless, unlock,
   empower, elevate, supercharge, unleash, game-changer, cutting-edge,
   revolutionary, one-stop, hassle-free, "not just X but Y", exclamation
   marks (except "#!" and "!=" in URLs/code); 无缝、一站式、赋能、极致、颠覆、助力、打造、全方位、轻松搞定、
   “不是…而是”、感叹号. Rewrite the sentence instead of adding an exception.
6. **Claims about what we forward stay narrow.** Allowed: official clients
   (Claude Code, Codex, and enabled tools), their official APIs, prompts
   passed through as-is, nothing injected, same model / no model swap. Not
   allowed: "full passthrough" / 全透传 (the gateway replaces device
   identifiers).
7. **Price claims carry their exceptions.** Wherever the 3%–30% range is
   stated, the model multiplier note is on the same screen. On the
   signed-out pages the Claude Fable 2.5× multiplier comes from
   `siteFacts.ts` and the note names no plan (a plan list typed into the
   copy drifts from the groups). Signed-in pages show each plan's own
   multipliers from its group. The key's max price limits the owner price
   accepted, not the amount paid: never call it "the most you pay".
8. **Describe selection as it works.** New sessions try lower prices first;
   a running session may stay on its account. Do not promise "always the
   cheapest".
9. **Errors say what to do next.** Cause in one sentence, then the action
   (top up, raise the key's max price, try again after a time). When only an
   administrator can help, the message states the cause and the view adds
   `<CommunityLink kind="admin" />` after it (the Telegram group, else the
   site contact, else a plain "contact the site administrator"). List the key
   in `src/lib/contact.ts`. Never write "contact the administrator" / 联系管理员
   into a message.

10. **Plain human speech, no backend lecturing or AI clichés.** Never
    explain internal mechanics, sync internals, or anti-abuse policy in
    user copy (banned: 为防套利, 同步更新, 按规则控制, 自动复查, 授权标记,
    属正常现象, 只用于展示, 零注入; English: `to prevent arbitrage`).
    Never open with bureaucratic filler or four-modifier translationese
    (banned: 本页显示…, 对应的官方上游…, 登录交接, 请注意, 温馨提示,
    系统会自动; English: `corresponding official upstream`, `please note`,
    `simply`). State only what the user can do and what happens next.
11. **Keep multi-platform copy provider-neutral.** Shared pages and
    multi-platform strings (Terms `terms.owner2`, FAQ `faq.a4`, hosted
    empty state `hosted.emptyOnboard`, multi-platform onboarding copy
    `onboard.leadMulti`, `onboard.riskBodyMulti`,
    `onboard.displayNamePlaceholder`) must not hardcode `Claude` or
    `Anthropic`. Keep Claude-specific notes (such as the Claude Fable
    2.5× model multiplier) explicitly scoped to Claude.
12. **American English and consistent units.** All English user-facing
    copy uses American English (`authorize`, `authorization`, `canceled`,
    `canceling`, `color`, `recognized`, `reorganization`). Time durations
    always put a space before the unit (`{s} s`, `{n} s`, `{n} min`,
    `{n} h`).
13. **Do not repeat dynamic `{tools}` lists on the same page.** State
    `{tools}` once where it adds context rather than repeating the same
    list across adjacent bullets or paragraphs.

## Microcopy checks

Short UI strings fail in their own ways. Before adding one:

- **No dash between clauses.** English: no em dash, no spaced en dash; use a
  comma, semicolon or colon. Ranges take an unspaced en dash: `{min}–{max}`.
  Chinese: no 破折号（——）.
- **Do not restate the label.** A line under a heading, tag or pressed button
  that says the same thing again goes (「待审核」 needs no 「等待管理员审核。」).
  A page lead says what the page does not already show.
- **One place per explanation.** If two strings say the same thing, keep one
  key and point both callers at it.
- **No vague failure.** Not "something went wrong" / 出错了. Say the result
  and the next step: "That did not work; try again." / 「没有成功，请再试一次。」
- **No filler or padding.** No "please note", "simply", "just", stacked
  hedges (「仅供参考」 after a figure that is already labelled), or lists of
  three where two items carry the meaning.
- **No promotional adjectives.** See rule 5.

## Glossary

One term per concept, in both languages. CI fails on the replaced words
(`copyStyle.spec.ts`, "one term per concept"). The check reads only what a
person sees: `{placeholders}` count as a value, and URLs, `code` spans and
model ids (`claude-…`, `gpt-…`) are skipped. English words match whole words
only, so "capacity", "recall" and `{cap}` never count as "cap" or "call".

| Concept | zh | en | Not |
|---|---|---|---|
| Provider's official list price, the reference for owner and max prices | 官方价 | official price | 官方标价, list price |
| Price display of owner price and max price | 官方价的 14% | 14% of the official price | `0.14 倍`, `0.14×` (inputs stay multipliers: `× 官方价`) |
| The computed base on receipts, usage and key lookup (this site's price table, cache and long-context rules included) | 标准价（明细行：标准计费） | standard price | 官方价 on receipts, 标准价值 |
| How a hosted account is sold in the sharing market | 出售方式 | sell as / way to sell | 共享档位 |
| An owner's price, seen by users | 号主定价 | owner price | 报价, 标价 |
| An owner's price, seen by the owner | 卖价 | your price | 报价, 标价 |
| The price a request was served at | 成交价 | matched price | 成交倍率, deal price |
| The key's limit on owner price | 最高价 | max price | 价格倍率, price cap, your cap |
| Per-model multiple (e.g. Claude Fable 2.5×) | 模型倍率（2.5 倍） | model multiplier (×2.5) | 模型倍数, model rate, model multiple |
| What a resale key's holder pays, on the standard price | 转卖价（× 标准价） | resale price (× standard price) | 转卖倍数, resale multiple |
| One API request | 请求 | request | 调用, call |
| Money taken from balance | 扣费 | charged | 实扣, 实际扣费 |
| Total a key may spend | 总额度 | spending limit | 额度上限, spending cap, cap |
| Per-window limit | 限额 | limit | cap |
| Key state / action | 可用、已停用 / 启用、停用 | Active, Disabled / Enable, Disable | 启用 as a state |
| Connect a machine | 接入 | set up | 配置 |
| The one-time command | 安装命令 | install command | 安装码, install code |
| Top-up asset | USDT | USDT | 稳定币, stablecoin |
| Your login on this site | 账户 | account | 账号 (on auth and account pages) |
| An upstream hosted account | 这个号 / 号 / 托管号（单平台时写具体平台如 Claude 号） | account / hosted account | 上游账号, 该账号 (on owner pages) |
| What the owner subscribed to | 订阅类型 | subscription type | 账号类型, 订阅套餐 (on owner pages), plan |
| Earnings taken back | 扣回 | reversal | 冲正 |
| Earnings to a wallet | 提现 | withdrawal / withdraw | payout |
| Authenticator sign-in | 两步验证 | two-step verification | two-factor |
| Where to get help | Telegram 群 | Telegram group | 联系管理员 / 客服 without a channel |

Receipts and usage rows keep the amounts and factors stored on the row
(`成交价 ×0.14`); they are records, not price displays.

## Chinese

Same facts as the English line, not a looser paraphrase. Full-width
punctuation, a space between Chinese and Latin words or numbers
("官方价 3%–30%"), no 感叹号.
