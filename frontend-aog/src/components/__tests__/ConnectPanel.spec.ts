import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { InstallCodeResponse, PublicSettings } from '@/types'

const api = vi.hoisted(() => ({ installCode: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, keysApi: { ...actual.keysApi, installCode: api.installCode } }
})

import ConnectPanel from '../ConnectPanel.vue'
import { useAppStore } from '@/stores/app'
import type { SupportedPlatform } from '@/lib/platforms'

const KEY = 'sk-test'

function mountPanel(opts: { supported?: boolean; codes?: boolean; keyId?: number; keyExpired?: boolean; platform?: SupportedPlatform | null } = {}) {
  setActivePinia(createPinia())
  if (opts.codes !== undefined) {
    useAppStore().$patch({
      settings: { api_base_url: 'https://ccyou.dev/v1', aitp_install_code_enabled: opts.codes } as unknown as PublicSettings
    })
  }
  return mount(ConnectPanel, {
    props: { apiKey: KEY, apiKeyId: opts.keyId ?? 5, supported: opts.supported, keyExpired: opts.keyExpired, platform: opts.platform },
    global: { plugins: [i18n] }
  })
}

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

const inTenMinutes = () => new Date(Date.now() + 10 * 60 * 1000).toISOString()
const reply = (code: string): InstallCodeResponse => ({ code, expires_at: inTenMinutes() })

async function pickShell(w: VueWrapper, label: string) {
  const tab = w.findAll('[role=tab]').find((b) => b.text() === label)
  expect(tab, label).toBeTruthy()
  await tab!.trigger('click')
}

const shortCommand = (w: VueWrapper) => w.find('[data-testid=connect-code-command] pre')
const origin = () => window.location.origin

enableAutoUnmount(afterEach)

beforeEach(() => {
  api.installCode.mockReset()
  i18n.global.locale.value = 'zh'
})

afterEach(() => {
  vi.useRealTimers()
})

describe('ConnectPanel', () => {
  it('leads with the AITP command and offers no manual environment-variable setup', () => {
    const w = mountPanel()
    const install = w.find('[data-testid=connect-install]')
    expect(install.exists()).toBe(true)
    expect(install.find('pre').text()).toContain('https://aitp.lol/setup.')
    expect(install.find('pre').text()).toContain("'sk-test'")
    expect(install.find('a').attributes('href')).toBe('https://github.com/2742zdz/AITP')
    expect(w.find('[data-testid=connect-manual]').exists()).toBe(false)
    expect(w.text()).not.toMatch(/ANTHROPIC_|环境变量|手动配置/)
    expect(w.text()).not.toMatch(/openai|codex|gemini/i)
  })

  it('shows a neutral note instead of setup steps for a key outside Claude Code groups', () => {
    const w = mountPanel({ supported: false })
    expect(w.find('[data-testid=connect-unsupported]').exists()).toBe(true)
    expect(w.find('pre').exists()).toBe(false)
  })

  it('explains a misconfigured API address without offering a manual setup', async () => {
    const w = mountPanel()
    const app = useAppStore()
    app.$patch({ settings: { api_base_url: 'https://[invalid]/" & echo X & rem "' } as never })
    await w.vm.$nextTick()
    expect(w.find('[data-testid=connect-install]').exists()).toBe(false)
    expect(w.find('[data-testid=connect-no-oneline]').exists()).toBe(true)
    expect(w.find('[data-testid=connect-no-oneline]').text()).toBe('本站的 API 地址配置有误，暂时无法生成一键命令。请联系站点管理员。')
    expect(w.find('[data-testid=connect-manual]').exists()).toBe(false)
    expect(w.text()).not.toContain('ANTHROPIC_')
  })

  it('renders platform-specific heading, flags, launch instructions and coexistence note', async () => {
    const cases: Array<{ platform: SupportedPlatform; heading: string; unixFlag: string; psFlag: string; after: string }> = [
      { platform: 'openai', heading: '用 AITP 一键接入 Codex', unixFlag: '--codex-only', psFlag: '-CodexOnly', after: 'codex 或 aitp codex' },
      { platform: 'antigravity', heading: '用 AITP 一键接入 Antigravity', unixFlag: '--antigravity-only', psFlag: '-AntigravityOnly', after: 'agy 或 aitp agy' },
      { platform: 'grok', heading: '用 AITP 一键接入 Grok', unixFlag: '--grok-only', psFlag: '-GrokOnly', after: 'legacy-stable / unified' }
    ]
    for (const c of cases) {
      const w = mountPanel({ codes: false, platform: c.platform })
      expect(w.get('h3').text()).toBe(c.heading)
      expect(w.get('[data-testid=connect-install] pre').text()).toContain(c.unixFlag)
      expect(w.get('[data-testid=connect-after-install]').text()).toContain(c.after)
      expect(w.get('[data-testid=connect-coexist]').text()).toContain('aitp ui')
      await pickShell(w, 'Windows')
      expect(w.get('[data-testid=connect-install] pre').text()).toContain(c.psFlag)
      w.unmount()
    }
  })

  it('clears install-code slots and drops in-flight replies when platform changes', async () => {
    const pending = deferred<InstallCodeResponse>()
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB')).mockReturnValueOnce(pending.promise)
    const w = mountPanel({ codes: true, platform: 'anthropic' })
    await w.get('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(true)

    await w.get('[data-testid=connect-code-generate]').trigger('click')
    await w.setProps({ platform: 'openai' })
    expect(shortCommand(w).exists()).toBe(false)
    pending.resolve(reply('XYWZXYWZXYWZ'))
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(false)
    expect(w.get('[data-testid=connect-code-generate]').text()).toBe('生成安装命令')
  })
})

describe('ConnectPanel install codes', () => {
  it('switch off: renders exactly the panel without codes', async () => {
    const on = mountPanel({ codes: false })
    const html = on.html()
    on.unmount()
    // Same markup as with no setting at all (older servers omit the field).
    const absent = mountPanel()
    useAppStore().$patch({ settings: { api_base_url: 'https://ccyou.dev/v1' } as unknown as PublicSettings })
    await absent.vm.$nextTick()
    expect(absent.html()).toBe(html)
    expect(html).not.toContain('connect-code')
    expect(absent.find('[data-testid=connect-install] pre').text()).toBe(
      "curl -fsSL https://aitp.lol/setup.sh | bash -s -- --base-url 'https://ccyou.dev' --api-key 'sk-test'"
    )
    expect(api.installCode).not.toHaveBeenCalled()
  })

  it('switch on: generates a short command per system and never shows the key-bearing command', async () => {
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    const w = mountPanel({ codes: true })
    expect(w.find('[data-testid=connect-install]').exists()).toBe(false)
    expect(w.find('[data-testid=connect-full]').exists()).toBe(false)
    expect(w.text()).not.toContain(KEY)
    expect(w.findAll('[role=tab]').map((t) => t.text())).toEqual(['macOS / Linux', 'Windows'])
    expect(w.find('[data-testid=connect-manual]').exists()).toBe(false)

    const button = w.find('[data-testid=connect-code-generate]')
    expect(button.text()).toBe('生成安装命令')
    await button.trigger('click')
    await flushPromises()
    expect(api.installCode).toHaveBeenCalledWith(5, 'unix')
    expect(shortCommand(w).text()).toBe(`curl -fsSL -X POST ${origin()}/i/Q7M2K9XW4TRB | bash`)
    expect(shortCommand(w).text()).not.toContain(KEY)
    // One explanation around the command: the lead says once, 10 minutes and no key inside.
    expect(w.get('[data-testid=connect-code-lead]').text()).toBe('命令只能用一次，10 分钟内有效，里面不含 Key。')
    // A first command replaced nothing: no "earlier commands" line yet.
    expect(w.find('[data-testid=connect-code-older]').exists()).toBe(false)
    expect(w.find('[data-testid=connect-code-expiry]').text()).toMatch(/^有效至 \d{2}:\d{2}$/)
    expect(w.find('[data-testid=connect-code-generate]').text()).toBe('重新生成')
    // Generating again: the earlier command still works until it expires, and that is said.
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRC'))
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=connect-code-older]').text()).toBe('之前生成的命令在过期前仍然有效。')
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()

    // Windows runs another script: the unix result is hidden until generated for it.
    await pickShell(w, 'Windows')
    expect(shortCommand(w).exists()).toBe(false)
    api.installCode.mockResolvedValueOnce(reply('0123456789AB'))
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(api.installCode).toHaveBeenLastCalledWith(5, 'powershell')
    // One line for both CMD and PowerShell.
    expect(shortCommand(w).text()).toBe(`powershell -c "irm ${origin()}/i/0123456789AB -Method Post | iex"`)
    expect(api.installCode).toHaveBeenCalledTimes(4)

    // Back on macOS / Linux, its own code is still bound there.
    await pickShell(w, 'macOS / Linux')
    expect(shortCommand(w).text()).toBe(`curl -fsSL -X POST ${origin()}/i/Q7M2K9XW4TRB | bash`)
  })

  it('a late response never overwrites the current selection', async () => {
    const unix = deferred<InstallCodeResponse>()
    const ps = deferred<InstallCodeResponse>()
    api.installCode.mockReturnValueOnce(unix.promise).mockReturnValueOnce(ps.promise)
    const w = mountPanel({ codes: true })

    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await pickShell(w, 'Windows')
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    ps.resolve(reply('PPPPPPPPPPPP'))
    await flushPromises()
    unix.resolve(reply('VVVVVVVVVVVV'))
    await flushPromises()
    expect(shortCommand(w).text()).toBe(`powershell -c "irm ${origin()}/i/PPPPPPPPPPPP -Method Post | iex"`)

    // Within one selection, only the latest request counts.
    const first = deferred<InstallCodeResponse>()
    const second = deferred<InstallCodeResponse>()
    api.installCode.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    await pickShell(w, 'macOS / Linux')
    expect(shortCommand(w).text()).toBe(`curl -fsSL -X POST ${origin()}/i/VVVVVVVVVVVV | bash`)
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    // The button is busy while a request runs; a second click comes after it settles.
    expect(w.find('[data-testid=connect-code-generate]').attributes('disabled')).toBeDefined()
    first.reject({ status: 0, message: 'network' })
    await flushPromises()
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    second.resolve(reply('SSSSSSSSSSSS'))
    await flushPromises()
    expect(shortCommand(w).text()).toBe(`curl -fsSL -X POST ${origin()}/i/SSSSSSSSSSSS | bash`)
  })

  it('switching to another key hides the result and drops in-flight responses', async () => {
    const pending = deferred<InstallCodeResponse>()
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB')).mockReturnValueOnce(pending.promise)
    const w = mountPanel({ codes: true, keyId: 5 })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(true)

    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await w.setProps({ apiKeyId: 6, apiKey: 'sk-other' })
    expect(shortCommand(w).exists()).toBe(false)
    pending.resolve(reply('XYWZXYWZXYWZ'))
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(false)
    expect(w.find('[data-testid=connect-code-generate]').text()).toBe('生成安装命令')
  })

  it('hides an expired command', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date', 'performance'] })
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    const w = mountPanel({ codes: true })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(true)

    vi.advanceTimersByTime(10 * 60 * 1000 + 5000)
    await w.vm.$nextTick()
    expect(shortCommand(w).exists()).toBe(false)
    expect(w.find('[data-testid=connect-code-expired]').text()).toBe('这条安装命令已过期，请重新生成。')
  })

  it('counts validity on the local monotonic clock, whatever the server or wall clock says', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date', 'performance'] })
    // A client clock running ahead makes the server time look past: still shown.
    api.installCode.mockResolvedValueOnce({ code: 'Q7M2K9XW4TRB', expires_at: new Date(Date.now() - 60_000).toISOString() })
    const w = mountPanel({ codes: true })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(true)

    // A wall clock set back does not keep the code alive past 10 minutes.
    vi.setSystemTime(Date.now() - 60 * 60 * 1000)
    vi.advanceTimersByTime(10 * 60 * 1000 + 5000)
    await w.vm.$nextTick()
    expect(shortCommand(w).exists()).toBe(false)
  })

  it('hides the code after a system sleep that paused the monotonic clock', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date', 'performance'] })
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    const w = mountPanel({ codes: true })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(true)

    // Only the wall clock moved on (performance.now() stood still); the tab becomes visible.
    vi.setSystemTime(Date.now() + 11 * 60 * 1000)
    document.dispatchEvent(new Event('visibilitychange'))
    await w.vm.$nextTick()
    expect(shortCommand(w).exists()).toBe(false)
    expect(w.find('[data-testid=connect-code-expired]').exists()).toBe(true)
  })

  it('hides the command exactly at the deadline (one-shot timer, not the 5 s ticker)', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date', 'performance'] })
    const pending = deferred<InstallCodeResponse>()
    api.installCode.mockReturnValueOnce(pending.promise)
    const w = mountPanel({ codes: true })
    await w.find('[data-testid=connect-code-generate]').trigger('click') // request starts: deadline = now + 10 min
    // The response comes 1234 ms later, so the 5 s ticker never fires exactly at the deadline.
    vi.advanceTimersByTime(1234)
    pending.resolve(reply('Q7M2K9XW4TRB'))
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(true)

    vi.advanceTimersByTime(10 * 60 * 1000 - 1234 - 1)
    await w.vm.$nextTick()
    expect(shortCommand(w).exists()).toBe(true)
    vi.advanceTimersByTime(1)
    await w.vm.$nextTick()
    expect(shortCommand(w).exists()).toBe(false)
    expect(w.find('[data-testid=connect-code-expired]').exists()).toBe(true)
  })

  it('leaves no timer behind after unmount', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date', 'performance'] })
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    const w = mountPanel({ codes: true })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(true)
    expect(vi.getTimerCount()).toBe(2) // 5 s ticker + deadline timer
    w.unmount()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('does not copy a command whose deadline passed 1 ms ago, even before any timer ran', async () => {
    // Only the clocks are fake: no ticker or deadline timer can fire during this test.
    vi.useFakeTimers({ toFake: ['Date', 'performance'] })
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    try {
      api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
      const w = mountPanel({ codes: true })
      await w.find('[data-testid=connect-code-generate]').trigger('click')
      await flushPromises()
      const copy = () => w.find('[data-testid=connect-code-command] button')

      await copy().trigger('click')
      await flushPromises()
      expect(writeText).toHaveBeenCalledTimes(1)
      expect(writeText).toHaveBeenLastCalledWith(`curl -fsSL -X POST ${origin()}/i/Q7M2K9XW4TRB | bash`)

      vi.advanceTimersByTime(10 * 60 * 1000 + 1)
      expect(shortCommand(w).exists()).toBe(true) // stale until something re-reads the clocks
      await copy().trigger('click')
      await flushPromises()
      expect(writeText).toHaveBeenCalledTimes(1)
      expect(shortCommand(w).exists()).toBe(false)
      expect(w.find('[data-testid=connect-code-expired]').exists()).toBe(true)
    } finally {
      Reflect.deleteProperty(navigator, 'clipboard')
    }
  })

  it('a response that arrives after the panel closed changes nothing', async () => {
    const pending = deferred<InstallCodeResponse>()
    api.installCode.mockReturnValueOnce(pending.promise)
    const intervals = vi.spyOn(window, 'setInterval')
    const w = mountPanel({ codes: true })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    w.unmount()
    pending.resolve(reply('Q7M2K9XW4TRB'))
    await flushPromises()
    expect(intervals).not.toHaveBeenCalled()
    intervals.mockRestore()
  })

  it('never shows a code it does not recognize', async () => {
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    const w = mountPanel({ codes: true })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(true)

    api.installCode.mockResolvedValueOnce({ code: "abc'; rm -rf ~", expires_at: inTenMinutes() })
    await pickShell(w, 'Windows')
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(false)
    expect(w.find('[data-testid=connect-code-error]').exists()).toBe(true)
  })

  it('shows API errors as text and still offers no key-bearing command', async () => {
    const cases: Array<[string | undefined, string]> = [
      ['AITP_INSTALL_CODE_RATE_LIMITED', '生成太频繁'],
      ['AITP_INSTALL_CODE_DISABLED', '本站已关闭一次性安装命令。刷新页面后可以复制完整命令。'],
      ['AITP_INSTALL_CODE_BASE_URL_INVALID', 'API 地址未配置或配置有误'],
      ['AITP_INSTALL_CODE_KEY_UNUSABLE', '已停用或过期'],
      ['AITP_INSTALL_CODE_PLATFORM_UNSUPPORTED', '这个 Key 的套餐暂不支持生成安装命令。'],
      [undefined, '生成失败']
    ]
    for (const [reason, text] of cases) {
      api.installCode.mockRejectedValueOnce({ status: 400, reason, message: 'network' })
      const w = mountPanel({ codes: true })
      await w.find('[data-testid=connect-code-generate]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=connect-code-error]').text()).toContain(text)
      expect(w.find('[data-testid=connect-full]').exists()).toBe(false)
      expect(w.text()).not.toContain(KEY)
      w.unmount()
    }

    // A failed regenerate keeps the previous, still valid command.
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB')).mockRejectedValueOnce({ status: 429, reason: 'AITP_INSTALL_CODE_RATE_LIMITED', message: 'x' })
    const w = mountPanel({ codes: true })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).text()).toContain('/i/Q7M2K9XW4TRB')
    expect(w.find('[data-testid=connect-code-error]').text()).toContain('生成太频繁')
  })

  it('falls back to today’s panel where no one-line command is possible', async () => {
    const w = mountPanel({ codes: true })
    useAppStore().$patch({ settings: { api_base_url: 'ftp://nope', aitp_install_code_enabled: true } as unknown as PublicSettings })
    await w.vm.$nextTick()
    expect(w.find('[data-testid=connect-code]').exists()).toBe(false)
    expect(w.find('[data-testid=connect-no-oneline]').exists()).toBe(true)
  })
})

describe('ConnectPanel install-code errors', () => {
  it('a rate limit adds the Retry-After wait; a 5xx with a reason is generic', async () => {
    const w = mountPanel({ codes: true })
    api.installCode.mockRejectedValueOnce({ status: 429, reason: 'AITP_INSTALL_CODE_RATE_LIMITED', message: 'x', retryAfter: 120 })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=connect-code-error]').text()).toBe('生成太频繁。2 分钟后可以再试。')
    api.installCode.mockRejectedValueOnce({ status: 503, reason: 'AITP_INSTALL_CODE_DISABLED', message: 'x' })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=connect-code-error]').text()).toBe(i18n.global.t('connect.codeErrFailed'))
  })
})

describe('ConnectPanel for an expired key', () => {
  it('offers no install command to generate or copy (codes on or off) and says why', async () => {
    for (const codes of [true, false]) {
      const w = mountPanel({ codes, keyExpired: true })
      expect(w.get('[data-testid=connect-expired]').text()).toBe(i18n.global.t('connect.expired'))
      expect(w.find('[data-testid=connect-code-generate]').exists()).toBe(false)
      expect(w.find('[data-testid=connect-install]').exists()).toBe(false)
      expect(w.find('pre').exists()).toBe(false)
      expect(w.text()).not.toContain(KEY)
      expect(api.installCode).not.toHaveBeenCalled()
      w.unmount()
    }
  })

  it('a key that expires while open hides a generated command', async () => {
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    const w = mountPanel({ codes: true })
    await w.find('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(shortCommand(w).exists()).toBe(true)
    await w.setProps({ keyExpired: true })
    expect(shortCommand(w).exists()).toBe(false)
    expect(w.find('[data-testid=connect-expired]').exists()).toBe(true)
  })

  it('shell tabs behave as tabs: one tab stop, arrows/Home/End select, a labelled panel (audit P2-16)', async () => {
    const w = mountPanel({ codes: true, keyId: 9 })
    const tabs = () => w.findAll('[role=tab]')
    const selected = () => tabs().findIndex((t) => t.attributes('aria-selected') === 'true')
    await tabs()[0].trigger('click')
    expect(tabs().map((t) => t.attributes('tabindex'))).toEqual(['0', '-1'])
    expect(tabs().every((t) => t.attributes('aria-controls') === 'connect-panel-9')).toBe(true)
    const panel = w.get('[role=tabpanel]')
    expect(panel.attributes('id')).toBe('connect-panel-9')
    expect(panel.attributes('aria-labelledby')).toBe('connect-tab-9-unix')
    await tabs()[0].trigger('keydown', { key: 'ArrowRight' })
    expect(selected()).toBe(1)
    expect(tabs().map((t) => t.attributes('tabindex'))).toEqual(['-1', '0'])
    expect(w.get('[role=tabpanel]').attributes('aria-labelledby')).toBe('connect-tab-9-powershell')
    // Wraps around.
    await tabs()[1].trigger('keydown', { key: 'ArrowRight' })
    expect(selected()).toBe(0)
    await tabs()[0].trigger('keydown', { key: 'End' })
    expect(selected()).toBe(1)
    await tabs()[1].trigger('keydown', { key: 'Home' })
    expect(selected()).toBe(0)
    await tabs()[0].trigger('keydown', { key: 'ArrowLeft' })
    expect(selected()).toBe(1)
    // Other keys are left alone.
    await tabs()[1].trigger('keydown', { key: 'a' })
    expect(selected()).toBe(1)
  })
})
