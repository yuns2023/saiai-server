import { describe, expect, it } from 'vitest'
import { CLIENT, connectSnippet, installCodeCommand, installCodeKind, isInstallCode } from '../connect'

describe('connect', () => {
  it('points the AITP client at the site', () => {
    expect(CLIENT.displayName).toBe('AITP')
    expect(CLIENT.installerBase).toBe('https://aitp.lol')
    expect(CLIENT.oneLineInstall).toBe(true)
  })

  it('builds the exact install command for each shell', () => {
    const key = 'sk-aaa_BBB-000'
    expect(connectSnippet('https://ccyou.example/v1', key, 'unix').command).toBe(
      "curl -fsSL https://aitp.lol/setup.sh | bash -s -- --base-url 'https://ccyou.example' --api-key 'sk-aaa_BBB-000'"
    )
    // Windows: one line that runs the same when pasted into CMD or PowerShell.
    expect(connectSnippet('https://ccyou.example/v1', key, 'powershell').command).toBe(
      'powershell -c "irm https://aitp.lol/setup.ps1 | iex; Install-Aitp -BaseUrl \'https://ccyou.example\' -ApiKey \'sk-aaa_BBB-000\'"'
    )
  })

  it('builds exact platform-specific setup flags for anthropic, openai, antigravity and grok', () => {
    const key = 'sk-aaa_BBB-000'
    expect(connectSnippet('https://ccyou.example/v1', key, 'unix', { platform: 'anthropic' }).command).toBe(
      "curl -fsSL https://aitp.lol/setup.sh | bash -s -- --base-url 'https://ccyou.example' --api-key 'sk-aaa_BBB-000'"
    )
    expect(connectSnippet('https://ccyou.example/v1', key, 'powershell', { platform: 'anthropic' }).command).toBe(
      'powershell -c "irm https://aitp.lol/setup.ps1 | iex; Install-Aitp -BaseUrl \'https://ccyou.example\' -ApiKey \'sk-aaa_BBB-000\'"'
    )
    expect(connectSnippet('https://ccyou.example/v1', key, 'unix', { platform: 'openai' }).command).toBe(
      "curl -fsSL https://aitp.lol/setup.sh | bash -s -- --codex-only --base-url 'https://ccyou.example' --api-key 'sk-aaa_BBB-000'"
    )
    expect(connectSnippet('https://ccyou.example/v1', key, 'powershell', { platform: 'openai' }).command).toBe(
      'powershell -c "irm https://aitp.lol/setup.ps1 | iex; Install-Aitp -CodexOnly -BaseUrl \'https://ccyou.example\' -ApiKey \'sk-aaa_BBB-000\'"'
    )
    expect(connectSnippet('https://ccyou.example/v1', key, 'unix', { platform: 'antigravity' }).command).toBe(
      "curl -fsSL https://aitp.lol/setup.sh | bash -s -- --antigravity-only --base-url 'https://ccyou.example' --api-key 'sk-aaa_BBB-000'"
    )
    expect(connectSnippet('https://ccyou.example/v1', key, 'powershell', { platform: 'antigravity' }).command).toBe(
      'powershell -c "irm https://aitp.lol/setup.ps1 | iex; Install-Aitp -AntigravityOnly -BaseUrl \'https://ccyou.example\' -ApiKey \'sk-aaa_BBB-000\'"'
    )
    expect(connectSnippet('https://ccyou.example/v1', key, 'unix', { platform: 'grok' }).command).toBe(
      "curl -fsSL https://aitp.lol/setup.sh | bash -s -- --grok-only --base-url 'https://ccyou.example' --api-key 'sk-aaa_BBB-000'"
    )
    expect(connectSnippet('https://ccyou.example/v1', key, 'powershell', { platform: 'grok' }).command).toBe(
      'powershell -c "irm https://aitp.lol/setup.ps1 | iex; Install-Aitp -GrokOnly -BaseUrl \'https://ccyou.example\' -ApiKey \'sk-aaa_BBB-000\'"'
    )
    // Omitted or null platform defaults to anthropic.
    expect(connectSnippet('https://ccyou.example/v1', key, 'unix', { platform: null }).command).toBe(
      "curl -fsSL https://aitp.lol/setup.sh | bash -s -- --base-url 'https://ccyou.example' --api-key 'sk-aaa_BBB-000'"
    )
  })

  it("quotes a key containing ' for each shell", () => {
    const key = "sk-it's"
    expect(connectSnippet('https://ccyou.example', key, 'unix').command).toBe(
      "curl -fsSL https://aitp.lol/setup.sh | bash -s -- --base-url 'https://ccyou.example' --api-key 'sk-it'\\''s'"
    )
    const win = connectSnippet('https://ccyou.example', key, 'powershell').command!
    expect(win).toBe(
      'powershell -c "irm https://aitp.lol/setup.ps1 | iex; Install-Aitp -BaseUrl \'https://ccyou.example\' -ApiKey \'sk-it\'\'s\'"'
    )
    // The Windows line wraps the PowerShell code in one pair of double quotes, so none may appear inside.
    expect(win.slice(win.indexOf('"') + 1, -1)).not.toContain('"')
  })

  it('keeps any gateway path in --base-url', () => {
    const s = connectSnippet('https://api.ccyou.example/relay/v1', 'k', 'unix')
    expect(s.command).toBe("curl -fsSL https://aitp.lol/setup.sh | bash -s -- --base-url 'https://api.ccyou.example/relay' --api-key 'k'")
  })

  it('can switch the one-line install off', () => {
    for (const shell of ['unix', 'powershell'] as const) {
      const s = connectSnippet('https://ccyou.example', 'k', shell, { oneLine: false })
      expect(s.command).toBeNull()
      expect(Object.keys(s).sort()).toEqual(['badBaseUrl', 'command'])
    }
  })

  it('never builds an install command from a base URL that is not an absolute http(s) URL', () => {
    const evil = 'https://[invalid]/" & echo X & rem "'
    for (const shell of ['unix', 'powershell'] as const) {
      const s = connectSnippet(evil, 'k', shell)
      expect(s.command).toBeNull()
      expect(s.badBaseUrl).toBe(true)
    }
    for (const bad of ['/relative', 'ftp://ccyou.example', 'javascript:alert(1)', 'https://ccyou.example\r\n& calc', '']) {
      expect(connectSnippet(bad, 'k', 'unix').command).toBeNull()
    }
  })

  it('uses the URL-serialized root, so quotes and spaces in a valid URL are percent-encoded', () => {
    const s = connectSnippet('https://ccyou.example/a" b/v1?x="y"#"z"', 'k', 'unix')
    expect(s.command).toBe("curl -fsSL https://aitp.lol/setup.sh | bash -s -- --base-url 'https://ccyou.example/a%22%20b' --api-key 'k'")
    expect(s.badBaseUrl).toBe(false)
    // The encoded form contains %, which CMD could expand, so Windows gets no one-liner.
    const w = connectSnippet('https://ccyou.example/a" b', 'k', 'powershell')
    expect(w.command).toBeNull()
    expect(w.badBaseUrl).toBe(false)
  })

  it('skips only the Windows one-liner when CMD or PowerShell would expand a value inside its double quotes', () => {
    for (const [root, key] of [
      ['https://ccyou.example/%OS%', 'k'],
      ['https://ccyou.example/$env:USERNAME', 'k'],
      ['https://ccyou.example/a`b', 'k'],
      ['https://ccyou.example/a!PATH!b', 'k'],
      ['https://ccyou.example', 'a"b'],
      ['https://ccyou.example', 'a$b'],
      ['https://ccyou.example', 'a%b%'],
      ['https://ccyou.example', 'a`b'],
      ['https://ccyou.example', 'a!b']
    ]) {
      expect(connectSnippet(root, key, 'powershell').command).toBeNull()
      expect(connectSnippet(root, key, 'unix').command).not.toBeNull()
    }
    expect(connectSnippet('https://ccyou.example', 'a\nb', 'unix').command).toBeNull()
    expect(connectSnippet('https://ccyou.example', 'a\nb', 'powershell').command).toBeNull()
  })

  it('builds the exact one-time install code command for each shell', () => {
    const origin = 'https://ccyou.dev'
    expect(installCodeCommand('unix', origin, 'Q7M2K9XW4TRB')).toBe('curl -fsSL -X POST https://ccyou.dev/i/Q7M2K9XW4TRB | bash')
    expect(installCodeCommand('powershell', origin, 'Q7M2K9XW4TRB')).toBe('powershell -c "irm https://ccyou.dev/i/Q7M2K9XW4TRB -Method Post | iex"')
    expect(installCodeCommand('unix', 'http://127.0.0.1:8080', 'Q7M2K9XW4TRB')).toBe('curl -fsSL -X POST http://127.0.0.1:8080/i/Q7M2K9XW4TRB | bash')
  })

  it('quotes an origin a shell could expand (an IPv6 literal is a glob in zsh)', () => {
    expect(installCodeCommand('unix', 'http://[::1]:8080', 'Q7M2K9XW4TRB')).toBe("curl -fsSL -X POST 'http://[::1]:8080/i/Q7M2K9XW4TRB' | bash")
    expect(installCodeCommand('powershell', 'http://[::1]:8080', 'Q7M2K9XW4TRB')).toBe(`powershell -c "irm 'http://[::1]:8080/i/Q7M2K9XW4TRB' -Method Post | iex"`)
  })

  it('maps shells to the script kind and recognizes codes', () => {
    expect(installCodeKind('unix')).toBe('unix')
    expect(installCodeKind('powershell')).toBe('powershell')
    expect(isInstallCode('Q7M2K9XW4TRB')).toBe(true)
    expect(isInstallCode('0123456789AB')).toBe(true)
    for (const bad of ['', 'q7m2k9xw4trb', 'Q7M2K9XW4TR', 'Q7M2K9XW4TRBX', 'Q7M2K9XW4TRI', 'Q7M2K9XW4TRO', "Q7M2K9XW4T'B", 'Q7M2K9XW4T B', null, 12]) {
      expect(isInstallCode(bad)).toBe(false)
    }
  })
})
