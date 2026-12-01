import { describe, expect, it } from 'vitest'
import { decideHostedOwner } from '../hostedOwnerPrompt'
import type { AdminGroup } from '@/types'

const group = (id: number, name: string, owner?: { id: number; email: string } | null) =>
  ({
    id,
    name,
    ...(owner === undefined
      ? {}
      : { hosted_owner_user_id: owner?.id ?? null, hosted_owner_email: owner?.email ?? null, hosted_owner_loaded: true })
  }) as unknown as AdminGroup

const amanda = group(2, 'amanda 的托管组', { id: 7, email: 'amanda@example.com' })
const bob = group(4, 'bob 的托管组', { id: 9, email: 'bob@example.com' })
const ordinary = group(3, 'Claude 默认', null)
const groups = [amanda, bob, ordinary]

describe('decideHostedOwner', () => {
  it('offers the owner for exactly one hosted group (ordinary groups may coexist)', () => {
    expect(decideHostedOwner({ groupIds: [3, 2], groups })).toEqual({
      kind: 'offer', groupId: 2, groupName: 'amanda 的托管组', ownerUserId: 7, ownerEmail: 'amanda@example.com'
    })
    expect(decideHostedOwner({ groupIds: [2, 2], groups }).kind).toBe('offer')
  })

  it('does nothing without a hosted group, without groups, or when the owner is already set', () => {
    expect(decideHostedOwner({ groupIds: [], groups })).toEqual({ kind: 'none' })
    expect(decideHostedOwner({ groupIds: [3], groups })).toEqual({ kind: 'none' })
    expect(decideHostedOwner({ groupIds: [2], groups, currentOwnerUserId: 7 })).toEqual({ kind: 'none' })
  })

  it('never asks on an edit that keeps the same bindings (in any order)', () => {
    expect(decideHostedOwner({ groupIds: [2, 3], groups, originalGroupIds: [3, 2] })).toEqual({ kind: 'none' })
    // Even a would-be warning stays silent when nothing changed.
    expect(decideHostedOwner({ groupIds: [2, 4], groups, originalGroupIds: [4, 2] })).toEqual({ kind: 'none' })
    // A changed set is judged on the final bindings.
    expect(decideHostedOwner({ groupIds: [3, 2], groups, originalGroupIds: [3] }).kind).toBe('offer')
    expect(decideHostedOwner({ groupIds: [3], groups, originalGroupIds: [3, 2] })).toEqual({ kind: 'none' })
  })

  it('only warns for hosted groups of two users', () => {
    const d = decideHostedOwner({ groupIds: [2, 4, 3], groups })
    expect(d.kind).toBe('warn_multiple')
    expect(d.kind === 'warn_multiple' && d.hosted.map((h) => h.ownerUserId)).toEqual([7, 9])
  })

  it('only warns when another user already owns the account', () => {
    expect(decideHostedOwner({ groupIds: [2], groups, currentOwnerUserId: 9, currentOwnerEmail: 'bob@example.com' })).toEqual({
      kind: 'warn_other_owner', currentOwnerUserId: 9, currentOwnerEmail: 'bob@example.com',
      groupId: 2, groupName: 'amanda 的托管组', ownerUserId: 7, ownerEmail: 'amanda@example.com'
    })
  })

  it('only warns when a selected group has no loaded owner mapping', () => {
    // Absent key (older server) or a group outside the loaded list.
    expect(decideHostedOwner({ groupIds: [2, 5], groups: [...groups, group(5, 'old')] })).toEqual({ kind: 'warn_not_loaded', groupIds: [5] })
    expect(decideHostedOwner({ groupIds: [2, 99], groups })).toEqual({ kind: 'warn_not_loaded', groupIds: [99] })
    expect(decideHostedOwner({ groupIds: [2], groups: [] })).toEqual({ kind: 'warn_not_loaded', groupIds: [2] })
    // The server's owner lookup failed: null owners there mean "unknown", not "ordinary".
    const failed = { ...ordinary, hosted_owner_loaded: false } as AdminGroup
    expect(decideHostedOwner({ groupIds: [3], groups: [failed] })).toEqual({ kind: 'warn_not_loaded', groupIds: [3] })
  })

  it('never reads unknown bindings as "no hosted group"', () => {
    expect(decideHostedOwner({ groupIds: [], groups, bindingsUnknown: true })).toEqual({ kind: 'warn_not_loaded', groupIds: [] })
  })

  it('falls back to the user id when the email is missing', () => {
    const noEmail = group(6, 'x', { id: 11, email: '' })
    const d = decideHostedOwner({ groupIds: [6], groups: [noEmail] })
    expect(d.kind === 'offer' && d.ownerEmail).toBe('#11')
  })
})
