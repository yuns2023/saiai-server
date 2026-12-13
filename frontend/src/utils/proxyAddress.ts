import type { Proxy } from '@/types'

/**
 * The address an account's requests really go through, for the admin account list: "socks5://1.2.3.4:1080",
 * an IPv6 host bracketed. Never the username or password. The proxy's name (e.g. the automatic
 * "自助托管 #N" of self-onboarding) says nothing about where traffic goes, so it is only the second line.
 */
export function proxyAddress(p: Pick<Proxy, 'protocol' | 'host' | 'port'>): string {
  // The admin form only requires a non-empty host: a hand-typed "user:pass@host" must not show its credentials.
  const bare = p.host.slice(p.host.lastIndexOf('@') + 1).trim()
  const host = bare.includes(':') && !bare.startsWith('[') ? `[${bare}]` : bare
  return `${p.protocol}://${host}:${p.port}`
}
