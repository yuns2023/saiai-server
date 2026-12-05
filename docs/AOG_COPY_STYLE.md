# ccyou.dev copy style (frontend-aog)

Applies to every user-facing string in `frontend-aog/src/i18n/locales/en.ts`
and `zh.ts`, and to English terminal errors that ccyou users see. ccyou is an
international site: write English first, then Chinese with the same facts.

## Rules

1. **State a fact the reader can check.** A number, a limit, what happens
   next. "Usage that costs $100 at Anthropic's list price costs $3–$30 here",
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
6. **Claims about what we forward stay narrow.** Allowed: official Claude
   Code client, Anthropic's official API, prompts passed through as-is,
   nothing injected, same model / no model swap. Not allowed: "full
   passthrough" / 全透传 (the gateway replaces device identifiers).
7. **Price claims carry their exceptions.** Wherever the 3%–30% range is
   stated, the model multiplier note (Fable 2.5× on Max/Ultra) is on the
   same screen. The key's price cap limits the owner price accepted, not
   the amount paid: never call it "the most you pay".
8. **Describe selection as it works.** New sessions try lower prices first;
   a running session may stay on its account. Do not promise "always the
   cheapest".
9. **Errors say what to do next.** Cause in one sentence, then the action
   (top up, raise the key's price cap, try again after a time).

## Chinese

Same facts as the English line, not a looser paraphrase. Full-width
punctuation, a space between Chinese and Latin words or numbers
("官方价 3%–30%"), no 感叹号.
