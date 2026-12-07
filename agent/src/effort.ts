import { AgentDoc, type ConversationId, configure, type Tx } from '@earendil-works/pi-durable'

export type Effort = 'low' | 'medium' | 'high'

export function validEffort(value: unknown): value is Effort | '' {
  return value === '' || value === 'low' || value === 'medium' || value === 'high'
}

export async function writeEffort(tx: Tx, conversation: ConversationId, effort: Effort | ''): Promise<void> {
  const wanted = effort === '' ? undefined : effort
  if ((await tx.doc(AgentDoc, conversation)).thinkingLevel === wanted) return
  await configure(tx, conversation, { thinkingLevel: wanted ?? null })
}
