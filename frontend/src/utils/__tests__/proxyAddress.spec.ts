import { describe, expect, it } from 'vitest'
import { proxyAddress } from '../proxyAddress'

describe('proxyAddress', () => {
  it('protocol, host and port; IPv6 bracketed once; no credentials', () => {
    expect(proxyAddress({ protocol: 'socks5', host: '203.0.113.7', port: 1080 })).toBe('socks5://203.0.113.7:1080')
    expect(proxyAddress({ protocol: 'http', host: 'proxy.example.invalid', port: 8080 })).toBe('http://proxy.example.invalid:8080')
    expect(proxyAddress({ protocol: 'socks5h', host: '2001:db8::1', port: 1080 })).toBe('socks5h://[2001:db8::1]:1080')
    expect(proxyAddress({ protocol: 'socks5h', host: '[2001:db8::1]', port: 1080 })).toBe('socks5h://[2001:db8::1]:1080')
    const withSecrets = { protocol: 'http', host: 'h.example.invalid', port: 3128, username: 'u', password: 'p' } as never
    expect(proxyAddress(withSecrets)).toBe('http://h.example.invalid:3128')
    // A hand-typed host with credentials in it never shows them.
    expect(proxyAddress({ protocol: 'http', host: 'user:pa@ss@h.example.invalid', port: 3128 })).toBe('http://h.example.invalid:3128')
  })
})
