import { ref } from 'vue'
import { decideHostedOwner, type HostedOwnerDecision, type HostedOwnerDecisionInput } from '@/utils/hostedOwnerPrompt'

export type HostedOwnerChoice = 'assign' | 'bind_only' | 'cancel'
export type HostedOwnerOffer = Extract<HostedOwnerDecision, { kind: 'offer' }>
export type HostedOwnerQuestion = Exclude<HostedOwnerDecision, { kind: 'none' }>

/**
 * The pre-save question of the account dialogs: render HostedOwnerPromptDialog with
 * `question` and `choose`, and await `resolvePlan` right before saving.
 */
export function useHostedOwnerPrompt() {
  const question = ref<HostedOwnerQuestion | null>(null)
  let resolver: ((choice: HostedOwnerChoice) => void) | null = null

  const choose = (choice: HostedOwnerChoice) => {
    const resolve = resolver
    resolver = null
    question.value = null
    resolve?.(choice)
  }

  const ask = (q: HostedOwnerQuestion) =>
    new Promise<HostedOwnerChoice>((resolve) => {
      // A question still open is answered "cancel" (never left hanging).
      resolver?.('cancel')
      question.value = q
      resolver = resolve
    })

  /**
   * proceed=false: the admin went back (do not save). plan: the offer to apply after a
   * successful save (null when there is nothing to do, a warning, or "only bind").
   */
  const resolvePlan = async (input: HostedOwnerDecisionInput): Promise<{ proceed: boolean; plan: HostedOwnerOffer | null }> => {
    const decision = decideHostedOwner(input)
    if (decision.kind === 'none') return { proceed: true, plan: null }
    const choice = await ask(decision)
    if (choice === 'cancel') return { proceed: false, plan: null }
    return { proceed: true, plan: decision.kind === 'offer' && choice === 'assign' ? decision : null }
  }

  return { question, choose, resolvePlan }
}
