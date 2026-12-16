import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountImportDataModal from '@/components/admin/account/ImportDataModal.vue'
import ProxyImportDataModal from '@/components/admin/proxy/ImportDataModal.vue'
import { checkImportPayloadPlatforms } from '@/utils/adminDataImport'

const showError = vi.fn()
const showSuccess = vi.fn()
const accountsImport = vi.fn()
const proxiesImport = vi.fn()

vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError, showSuccess }) }))
vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: { importData: (...args: unknown[]) => accountsImport(...args) },
    proxies: { importData: (...args: unknown[]) => proxiesImport(...args) }
  }
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const okResult = { proxy_created: 0, proxy_reused: 0, proxy_failed: 0, account_created: 1, account_failed: 0, errors: [] }

const account = (name: string, platform: unknown) => ({
  name, platform, type: 'apikey', credentials: {}, concurrency: 1, priority: 1
})

const payload = (accounts: unknown[]) => ({ exported_at: '2026-12-16T00:00:00Z', proxies: [], accounts })

async function submitFile(component: typeof AccountImportDataModal, data: unknown) {
  const wrapper = mount(component, {
    props: { show: true },
    global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } }
  })
  const text = JSON.stringify(data)
  const input = wrapper.find('input[type="file"]')
  const file = new File([text], 'data.json', { type: 'application/json' })
  Object.defineProperty(file, 'text', { value: () => Promise.resolve(text) })
  Object.defineProperty(input.element, 'files', { value: [file] })
  await input.trigger('change')
  await wrapper.find('form').trigger('submit')
  await flushPromises()
  return wrapper
}

describe('data import: unsupported platforms', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    accountsImport.mockResolvedValue(okResult)
    proxiesImport.mockResolvedValue(okResult)
  })

  it('checkImportPayloadPlatforms lists every unsupported account and accepts supported-only files', () => {
    const bad = checkImportPayloadPlatforms(payload([
      account('a', 'anthropic'), account('g', 'gemini'), account('o', 'openai'), account('x', undefined), account('', 'sora')
    ]))
    expect(bad).toEqual({
      ok: false,
      unsupported: [
        { index: 1, name: 'g', platform: 'gemini' },
        { index: 3, name: 'x', platform: '(missing)' },
        { index: 4, name: '#5', platform: 'sora' }
      ]
    })
    const good = checkImportPayloadPlatforms(payload([account('a', 'anthropic'), account('o', 'openai')]))
    expect(good.ok).toBe(true)
    // Proxy-only files have no accounts to check.
    expect(checkImportPayloadPlatforms({ exported_at: 'x', proxies: [] }).ok).toBe(true)
  })

  it('account import rejects the whole file and lists each retired account, without calling the API', async () => {
    const w = await submitFile(AccountImportDataModal, payload([account('keep', 'anthropic'), account('old-gemini', 'gemini'), account('old-ag', 'antigravity')]))
    expect(accountsImport).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.accounts.dataImportUnsupportedPlatforms')
    const items = w.get('[data-testid="import-unsupported-platforms"]').findAll('li').map((li) => li.text())
    expect(items).toEqual(['accounts[1] old-gemini — gemini', 'accounts[2] old-ag — antigravity'])
  })

  it('account import sends a supported-only file unchanged', async () => {
    const data = payload([account('a', 'anthropic'), account('o', 'openai')])
    const w = await submitFile(AccountImportDataModal, data)
    expect(accountsImport).toHaveBeenCalledWith({ data, skip_default_group_bind: true })
    expect(w.find('[data-testid="import-unsupported-platforms"]').exists()).toBe(false)
  })

  it('proxy import applies the same check to the shared payload', async () => {
    const w = await submitFile(ProxyImportDataModal, payload([account('old', 'gemini')]))
    expect(proxiesImport).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.proxies.dataImportUnsupportedPlatforms')
    expect(w.get('[data-testid="import-unsupported-platforms"]').text()).toContain('accounts[0] old — gemini')
  })
})
