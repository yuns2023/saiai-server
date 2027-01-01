/** Connect panel after the first-run rework: one explanation around the command, and the zero-balance hint. */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { InstallCodeResponse, PublicSettings, User } from '@/types'

const api = vi.hoisted(() => ({ installCode: vi.fn(), me: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, keysApi: { ...actual.keysApi, installCode: api.installCode }, authApi: { ...actual.authApi, me: api.me } }
})

import ConnectPanel from '../ConnectPanel.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const USER = { id: 5, email: 'a@b.c', username: 'a', balance: 10, run_mode: 'standard' } as User

function mountPanel(opts: { codes?: boolean; justCreated?: boolean; spendsWallet?: boolean; keyDisabled?: boolean; keyExpired?: boolean; stored?: Partial<User>; locale?: 'zh' | 'en' } = {}) {
  setActivePinia(createPinia())
  useAppStore().$patch({ settings: { api_base_url: 'https://ccyou.dev/v1', aitp_install_code_enabled: opts.codes ?? true } as unknown as PublicSettings })
  const auth = useAuthStore()
  auth.token = 'token'
  auth.user = { ...USER, ...opts.stored } as User
  i18n.global.locale.value = opts.locale ?? 'zh'
  return mount(ConnectPanel, {
    props: { apiKey: 'sk-test', apiKeyId: 5, justCreated: opts.justCreated, spendsWallet: opts.spendsWallet, keyDisabled: opts.keyDisabled, keyExpired: opts.keyExpired },
    global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } }
  })
}

/** How many times a message appears in the panel text. */
const times = (text: string, needle: string) => text.split(needle).length - 1

enableAutoUnmount(afterEach)
beforeEach(() => {
  api.installCode.mockReset()
  api.me.mockReset()
})

describe('ConnectPanel strings around the command', () => {
  it('just created (codes on): the created line once, the lead once, no separate "run claude" or validity lines', async () => {
    api.installCode.mockResolvedValueOnce({ code: 'Q7M2K9XW4TRB', expires_at: new Date(Date.now() + 600_000).toISOString() } as InstallCodeResponse)
    const w = mountPanel({ justCreated: true })
    await flushPromises()
    const text = w.text()
    expect(w.get('[data-testid=key-created-next]').text()).toBe('Key 已创建。复制下面的安装命令，在终端运行一次，然后运行 claude。')
    expect(times(text, '命令只能用一次，10 分钟内有效，里面不含 Key。')).toBe(1)
    expect(times(text, '运行 claude')).toBe(1)
    expect(w.find('[data-testid=connect-after-install]').exists()).toBe(false)
    expect(text).not.toContain('10 分钟内有效，只能使用一次')
    expect(text).not.toContain('一次性短命令')
    expect(w.get('[data-testid=connect-hint]').text()).toContain('安装 AITP，保存这个 Key 并在后台启动。')
    expect(times(text, '在终端运行一次')).toBe(1)
  })

  it('opened later (not just created): shows platform launch instruction once', () => {
    const w = mountPanel()
    expect(w.find('[data-testid=key-created-next]').exists()).toBe(false)
    expect(w.get('[data-testid=connect-after-install]').text()).toBe('装好后运行 claude，或直接打开 VS Code 的 Claude Code 插件。')
    expect(times(w.text(), '运行 claude')).toBe(1)
  })

  it('codes off: the same rule for the full command', () => {
    const created = mountPanel({ codes: false, justCreated: true })
    expect(created.get('[data-testid=key-created-next]').text()).toBe('Key 已创建。复制下面的命令，在终端运行一次，然后运行 claude。')
    expect(created.find('[data-testid=connect-after-install]').exists()).toBe(false)
    expect(times(created.text(), '运行 claude')).toBe(1)
    created.unmount()
    const later = mountPanel({ codes: false, locale: 'en' })
    expect(later.get('[data-testid=connect-after-install]').text()).toBe('Then run claude, or open the Claude Code extension in VS Code.')
    expect(later.get('[data-testid=connect-hint]').text()).toContain('Installs AITP, saves this key and starts it in the background.')
  })

  it('a refused key says how to fix it (enable under More)', async () => {
    api.installCode.mockRejectedValueOnce({ status: 400, reason: 'AITP_INSTALL_CODE_KEY_UNUSABLE', message: 'x' })
    const w = mountPanel()
    await w.get('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=connect-code-error]').text()).toBe('这个 Key 已停用或过期，不能生成安装命令。停用的 Key 可以在「更多」里启用。')
  })
})

describe('ConnectPanel zero-balance hint', () => {
  const hint = '[data-testid=connect-zero-balance]'

  it('a wallet key: the balance is read again on open; 0 is said with a top-up link', async () => {
    api.me.mockResolvedValueOnce({ ...USER, balance: 0 })
    const w = mountPanel({ spendsWallet: true })
    // Before the read answers nothing is said (the stored copy says $10, which may be old).
    expect(w.find(hint).exists()).toBe(false)
    await flushPromises()
    expect(api.me).toHaveBeenCalledTimes(1)
    expect(w.get(hint).text()).toBe('余额为 $0.00，充值后才能使用。 去充值')
    expect(w.get(hint).findComponent(RouterLinkStub).props('to')).toBe('/billing')
  })

  it('in English', async () => {
    api.me.mockResolvedValueOnce({ ...USER, balance: 0 })
    const w = mountPanel({ spendsWallet: true, locale: 'en' })
    await flushPromises()
    expect(w.get(hint).text()).toBe('Your balance is $0.00. Top up before using your key. Top up')
  })

  it('a balance above 0: nothing', async () => {
    api.me.mockResolvedValueOnce({ ...USER, balance: 3 })
    const w = mountPanel({ spendsWallet: true, stored: { balance: 0 } })
    await flushPromises()
    expect(w.find(hint).exists()).toBe(false)
  })

  it('the read fails: unknown, nothing said (even when the stored copy says 0)', async () => {
    api.me.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    const w = mountPanel({ spendsWallet: true, stored: { balance: 0 } })
    await flushPromises()
    expect(w.find(hint).exists()).toBe(false)
  })

  it('an answer without a balance: nothing', async () => {
    api.me.mockResolvedValueOnce({ ...USER, balance: undefined })
    const w = mountPanel({ spendsWallet: true })
    await flushPromises()
    expect(w.find(hint).exists()).toBe(false)
  })

  it('a key not known to spend the wallet (free self-use, subscription, unknown): no read, no hint', async () => {
    const w = mountPanel({ spendsWallet: false, stored: { balance: 0 } })
    await flushPromises()
    expect(api.me).not.toHaveBeenCalled()
    expect(w.find(hint).exists()).toBe(false)
  })

  it('the plan list arrives after the panel opened: reads then', async () => {
    api.me.mockResolvedValueOnce({ ...USER, balance: 0 })
    const w = mountPanel({ spendsWallet: false })
    await flushPromises()
    expect(api.me).not.toHaveBeenCalled()
    await w.setProps({ spendsWallet: true })
    await flushPromises()
    expect(api.me).toHaveBeenCalledTimes(1)
    expect(w.find(hint).exists()).toBe(true)
  })

  it('a top-up seen by a later read (the 60 s refresh) removes the hint', async () => {
    api.me.mockResolvedValueOnce({ ...USER, balance: 0 })
    const w = mountPanel({ spendsWallet: true })
    await flushPromises()
    expect(w.find(hint).exists()).toBe(true)
    api.me.mockResolvedValueOnce({ ...USER, balance: 20 })
    await useAuthStore().refreshUser()
    await flushPromises()
    expect(w.find(hint).exists()).toBe(false)
  })

  it('simple run mode (no balance gate) or a mode the server did not state: no hint', async () => {
    for (const run_mode of ['simple', undefined]) {
      api.me.mockResolvedValueOnce({ ...USER, balance: 0, run_mode } as User)
      const w = mountPanel({ spendsWallet: true })
      await flushPromises()
      expect(w.find(hint).exists(), String(run_mode)).toBe(false)
      w.unmount()
    }
  })

  it('a read the store dropped (the session token changed while it ran, e.g. another tab switched accounts): not fresh', async () => {
    localStorage.setItem('auth_token', 'tok-A')
    let release!: (u: User) => void
    api.me.mockReturnValueOnce(new Promise<User>((r) => (release = r)))
    const w = mountPanel({ spendsWallet: true, stored: { balance: 0 } })
    await flushPromises()
    localStorage.setItem('auth_token', 'tok-B')
    release({ ...USER, balance: 0 })
    await flushPromises()
    expect(w.find(hint).exists()).toBe(false)
    localStorage.removeItem('auth_token')
  })

  it('an expired or unsupported key shows its note, never the hint', async () => {
    api.me.mockResolvedValue({ ...USER, balance: 0 })
    setActivePinia(createPinia())
    const auth = useAuthStore()
    auth.token = 'token'
    auth.user = USER
    i18n.global.locale.value = 'zh'
    for (const props of [{ keyExpired: true }, { supported: false }]) {
      const w = mount(ConnectPanel, { props: { apiKey: 'sk-test', apiKeyId: 5, spendsWallet: true, ...props }, global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } } })
      await flushPromises()
      expect(w.find(hint).exists(), JSON.stringify(props)).toBe(false)
      w.unmount()
    }
  })
})

describe('ConnectPanel on a key switched off while open', () => {
  const reply = (code: string) => ({ code, expires_at: new Date(Date.now() + 600_000).toISOString() }) as InstallCodeResponse

  it('a shown command disappears with every install action, and the panel says why (codes on)', async () => {
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    const w = mountPanel()
    await w.get('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=connect-code-command]').exists()).toBe(true)
    await w.setProps({ keyDisabled: true })
    expect(w.find('pre').exists()).toBe(false)
    expect(w.find('[data-testid=connect-code-generate]').exists()).toBe(false)
    expect(w.findAll('button').some((b) => b.text().includes('复制'))).toBe(false)
    expect(w.get('[data-testid=connect-disabled]').text()).toBe('这个 Key 已停用，不能接入。在「更多」里启用后再生成安装命令。')
    // Enabled again: the old command does not come back; a new one must be generated.
    await w.setProps({ keyDisabled: false })
    expect(w.find('[data-testid=connect-code-command]').exists()).toBe(false)
    expect(w.get('[data-testid=connect-code-generate]').text()).toBe('生成安装命令')
  })

  it('codes off: the full command and its copy button go too', async () => {
    const w = mountPanel({ codes: false })
    expect(w.find('[data-testid=connect-install] pre').exists()).toBe(true)
    await w.setProps({ keyDisabled: true })
    expect(w.find('pre').exists()).toBe(false)
    expect(w.find('[data-testid=connect-install]').exists()).toBe(false)
  })

  it('a generate answer that arrives after the key was switched off shows nothing, even once enabled again', async () => {
    let release!: (v: InstallCodeResponse) => void
    api.installCode.mockReturnValueOnce(new Promise<InstallCodeResponse>((r) => (release = r)))
    const w = mountPanel()
    await w.get('[data-testid=connect-code-generate]').trigger('click')
    await w.setProps({ keyDisabled: true })
    release(reply('Q7M2K9XW4TRB'))
    await flushPromises()
    await w.setProps({ keyDisabled: false })
    await flushPromises()
    expect(w.find('[data-testid=connect-code-command]').exists()).toBe(false)
    expect(w.text()).not.toContain('Q7M2K9XW4TRB')
  })

  it('opened on a disabled key: no install actions at all', () => {
    const w = mountPanel({ keyDisabled: true })
    expect(w.find('[data-testid=connect-code-generate]').exists()).toBe(false)
    expect(w.find('pre').exists()).toBe(false)
  })
})

describe('ConnectPanel validity minutes', () => {
  it('the lead takes the minutes from the same constant as the countdown (zh and en)', () => {
    expect(mountPanel().get('[data-testid=connect-code-lead]').text()).toBe('命令只能用一次，10 分钟内有效，里面不含 Key。')
    expect(mountPanel({ locale: 'en' }).get('[data-testid=connect-code-lead]').text()).toBe('The command works once, for 10 minutes, and does not contain the key.')
  })
})

describe('ConnectPanel on a just-created key: the install command comes without a click', () => {
  const reply = (code: string) => ({ code, expires_at: new Date(Date.now() + 600_000).toISOString() }) as InstallCodeResponse
  const command = (w: ReturnType<typeof mountPanel>) => w.find('[data-testid=connect-code-command] pre')

  it('requests one command on open and shows it, with 重新生成 as the button', async () => {
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    const w = mountPanel({ justCreated: true })
    await flushPromises()
    expect(api.installCode).toHaveBeenCalledTimes(1)
    expect(api.installCode).toHaveBeenCalledWith(5, expect.any(String))
    expect(command(w).text()).toContain('/i/Q7M2K9XW4TRB')
    expect(w.get('[data-testid=connect-code-generate]').text()).toBe('重新生成')
  })

  it('not just created, codes off, disabled or unsupported: nothing is requested', async () => {
    for (const opts of [{}, { justCreated: true, codes: false }, { justCreated: true, keyDisabled: true }, { justCreated: true, keyExpired: true }]) {
      const w = mountPanel(opts)
      await flushPromises()
      w.unmount()
    }
    expect(api.installCode).not.toHaveBeenCalled()
    setActivePinia(createPinia())
    useAppStore().$patch({ settings: { api_base_url: 'https://ccyou.dev/v1', aitp_install_code_enabled: true } as unknown as PublicSettings })
    mount(ConnectPanel, { props: { apiKey: 'sk-test', apiKeyId: 6, justCreated: true, supported: false }, global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } } })
    await flushPromises()
    expect(api.installCode).not.toHaveBeenCalled()
  })

  it('closing and opening the panel again does not request another one; the button still does', async () => {
    api.installCode.mockResolvedValue(reply('Q7M2K9XW4TRB'))
    mountPanel({ justCreated: true }).unmount()
    await flushPromises()
    const again = mountPanel({ justCreated: true })
    await flushPromises()
    expect(api.installCode).toHaveBeenCalledTimes(1)
    expect(command(again).exists()).toBe(false)
    await again.get('[data-testid=connect-code-generate]').trigger('click')
    await flushPromises()
    expect(api.installCode).toHaveBeenCalledTimes(2)
    expect(command(again).exists()).toBe(true)
  })

  it('the other shell tab gets its own command once', async () => {
    api.installCode.mockResolvedValue(reply('Q7M2K9XW4TRB'))
    const w = mountPanel({ justCreated: true })
    await flushPromises()
    const tabs = w.findAll('[role=tab]')
    const other = tabs.find((t) => t.attributes('aria-selected') !== 'true')!
    await other.trigger('click')
    await flushPromises()
    expect(api.installCode).toHaveBeenCalledTimes(2)
    expect(new Set(api.installCode.mock.calls.map((c) => c[1]))).toEqual(new Set(['unix', 'powershell']))
    await tabs.find((t) => t !== other)!.trigger('click')
    await flushPromises()
    expect(api.installCode).toHaveBeenCalledTimes(2)
  })

  it('the codes switch arriving after the panel opened still triggers the one request', async () => {
    api.installCode.mockResolvedValueOnce(reply('Q7M2K9XW4TRB'))
    const w = mountPanel({ justCreated: true, codes: false })
    await flushPromises()
    expect(api.installCode).not.toHaveBeenCalled()
    useAppStore().$patch({ settings: { api_base_url: 'https://ccyou.dev/v1', aitp_install_code_enabled: true } as unknown as PublicSettings })
    await flushPromises()
    expect(api.installCode).toHaveBeenCalledTimes(1)
    expect(command(w).exists()).toBe(true)
  })

  it('a failed automatic request shows the error and the generate button', async () => {
    api.installCode.mockRejectedValueOnce({ status: 503, message: 'x' })
    const w = mountPanel({ justCreated: true })
    await flushPromises()
    expect(w.find('[data-testid=connect-code-error]').exists()).toBe(true)
    expect(w.get('[data-testid=connect-code-generate]').text()).toBe('生成安装命令')
  })

  it('the created line follows the command: generating, then copy; after reopening or a failure, the button', async () => {
    let release!: (v: InstallCodeResponse) => void
    api.installCode.mockReturnValueOnce(new Promise<InstallCodeResponse>((r) => (release = r)))
    const w = mountPanel({ justCreated: true })
    const next = () => w.get('[data-testid=key-created-next]').text()
    expect(next()).toBe('Key 已创建。正在生成安装命令…')
    release(reply('Q7M2K9XW4TRB'))
    await flushPromises()
    expect(next()).toBe('Key 已创建。复制下面的安装命令，在终端运行一次，然后运行 claude。')
    w.unmount()
    const again = mountPanel({ justCreated: true })
    await flushPromises()
    expect(again.get('[data-testid=key-created-next]').text()).toBe('Key 已创建。点「生成安装命令」，在终端运行一次，然后运行 claude。')
    again.unmount()
    api.installCode.mockRejectedValueOnce({ status: 503, message: 'x' })
    const failed = mount(ConnectPanel, { props: { apiKey: 'sk-test', apiKeyId: 7, justCreated: true }, global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } } })
    await flushPromises()
    expect(failed.get('[data-testid=key-created-next]').text()).toBe('Key 已创建。点「生成安装命令」，在终端运行一次，然后运行 claude。')
  })

  it('replies for the two shells arriving in reverse order each land on their own tab', async () => {
    const release: Record<string, (v: InstallCodeResponse) => void> = {}
    api.installCode.mockImplementation((_id: number, sh: string) => new Promise<InstallCodeResponse>((r) => (release[sh] = r)))
    const w = mountPanel({ justCreated: true })
    const tabs = w.findAll('[role=tab]')
    const first = tabs.find((t) => t.attributes('aria-selected') === 'true')!
    const other = tabs.find((t) => t !== first)!
    await other.trigger('click')
    expect(Object.keys(release).sort()).toEqual(['powershell', 'unix'])
    const firstShell = api.installCode.mock.calls[0][1] as string
    const otherShell = api.installCode.mock.calls[1][1] as string
    release[otherShell](reply('BBBBBBBBBBBB'))
    release[firstShell](reply('AAAAAAAAAAAA'))
    await flushPromises()
    expect(command(w).text()).toContain('/i/BBBBBBBBBBBB')
    await first.trigger('click')
    expect(command(w).text()).toContain('/i/AAAAAAAAAAAA')
    expect(api.installCode).toHaveBeenCalledTimes(2)
  })

  it('an automatic reply that arrives after the key changed or was switched off shows nothing', async () => {
    let release!: (v: InstallCodeResponse) => void
    api.installCode.mockReturnValueOnce(new Promise<InstallCodeResponse>((r) => (release = r)))
    const w = mountPanel({ justCreated: true })
    await w.setProps({ keyDisabled: true })
    release(reply('Q7M2K9XW4TRB'))
    await flushPromises()
    await w.setProps({ keyDisabled: false })
    await flushPromises()
    expect(w.text()).not.toContain('Q7M2K9XW4TRB')
    expect(api.installCode).toHaveBeenCalledTimes(1)
  })
})
