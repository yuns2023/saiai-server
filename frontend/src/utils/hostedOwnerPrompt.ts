// Whether saving an account's admin group bindings should offer to make the
// owner of a hosted group (托管组) the account's owner. Pure: the create and
// edit dialogs ask before saving; the guarded owner write
// (expect_hosted_group_id) re-checks on the server after the save.
import type { AdminGroup } from '@/types'

export interface HostedGroupRef {
  groupId: number
  groupName: string
  ownerUserId: number
  ownerEmail: string
}

export type HostedOwnerDecision =
  | { kind: 'none' }
  /** Exactly one hosted group among the final bindings and no owner yet: offer the one-click owner. */
  | ({ kind: 'offer' } & HostedGroupRef)
  /** Hosted groups of two or more users: warn only. */
  | { kind: 'warn_multiple'; hosted: HostedGroupRef[] }
  /** The account already has another owner: warn only. */
  | ({ kind: 'warn_other_owner'; currentOwnerUserId: number; currentOwnerEmail: string | null } & HostedGroupRef)
  /** Some selected group's owner mapping is not loaded: warn only. */
  | { kind: 'warn_not_loaded'; groupIds: number[] }

export interface HostedOwnerDecisionInput {
  /** The final admin binding set that will be saved. */
  groupIds: readonly number[]
  /** The loaded admin group list (carries hosted_owner_user_id / hosted_owner_email). */
  groups: readonly AdminGroup[]
  /** Edit only: the bindings before the edit (unchanged bindings never prompt). */
  originalGroupIds?: readonly number[] | null
  currentOwnerUserId?: number | null
  currentOwnerEmail?: string | null
  /** The bindings themselves are unknown (create with no group while the group list is not loaded). */
  bindingsUnknown?: boolean
}

const sameSet = (a: readonly number[], b: readonly number[]) => {
  const left = new Set(a)
  const right = new Set(b)
  return left.size === right.size && [...left].every((id) => right.has(id))
}

export function decideHostedOwner(input: HostedOwnerDecisionInput): HostedOwnerDecision {
  // Unknown is never read as "no hosted group": warn only (no group ids to name).
  if (input.bindingsUnknown) return { kind: 'warn_not_loaded', groupIds: [] }
  const groupIds = [...new Set(input.groupIds)]
  if (groupIds.length === 0) return { kind: 'none' }
  if (input.originalGroupIds && sameSet(groupIds, input.originalGroupIds)) return { kind: 'none' }

  const byId = new Map(input.groups.map((g) => [g.id, g]))
  const notLoaded: number[] = []
  const hosted: HostedGroupRef[] = []
  for (const id of groupIds) {
    const group = byId.get(id)
    // A group outside the loaded list, an older server, or a failed owner lookup: unknown.
    if (!group || group.hosted_owner_loaded !== true) {
      notLoaded.push(id)
      continue
    }
    const ownerUserId = group.hosted_owner_user_id
    if (typeof ownerUserId === 'number' && ownerUserId > 0) {
      hosted.push({
        groupId: id,
        groupName: group.name,
        ownerUserId,
        ownerEmail: group.hosted_owner_email || `#${ownerUserId}`
      })
    }
  }
  if (notLoaded.length > 0) return { kind: 'warn_not_loaded', groupIds: notLoaded }
  if (hosted.length === 0) return { kind: 'none' }
  const owners = new Set(hosted.map((h) => h.ownerUserId))
  if (owners.size > 1) return { kind: 'warn_multiple', hosted }

  const only = hosted[0]
  const current = input.currentOwnerUserId ?? null
  if (current === only.ownerUserId) return { kind: 'none' }
  if (current !== null && current > 0) {
    return { kind: 'warn_other_owner', currentOwnerUserId: current, currentOwnerEmail: input.currentOwnerEmail ?? null, ...only }
  }
  return { kind: 'offer', ...only }
}

/** What the post-save owner step needs: the accounts actually saved with the hosted group. */
export interface HostedOwnerAssignRequest extends HostedGroupRef {
  accounts: Array<{ id: number; name: string }>
}
