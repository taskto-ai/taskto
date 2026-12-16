import type { Context } from '@earendil-works/chord/context'
import { type ConversationId, type Harness, LiveDoc, type SubmissionId } from '@earendil-works/pi-durable'

export type SubmissionAbort = 'aborted' | 'settled' | 'not_found'

export type SubmissionTarget = { submission: SubmissionId } | { requestId: string }

export async function abortSubmission(
  harness: Harness,
  conversationId: ConversationId,
  target: SubmissionTarget,
  context: Context,
): Promise<SubmissionAbort> {
  const conversation = await harness.conversation(conversationId, context)
  if (!conversation) return 'not_found'
  const submissionId =
    'submission' in target
      ? target.submission
      : (await conversation.commit((tx) => tx.submissionByRequest(conversationId, target.requestId), context))?.id
  if (submissionId === undefined) return 'not_found'
  const submission = await harness.submission(submissionId, context)
  if (!submission || (await submission.status(context)).conversationId !== conversationId) return 'not_found'
  const result = await harness.abortSubmission(submissionId, context, conversationId)
  if (result !== 'already_placed') return result
  const task = await conversation.commit(async (tx) => {
    const run = (await tx.doc(LiveDoc, conversationId)).run
    return run?.inputs.includes(submissionId) ? run.taskId : undefined
  }, context)
  if (task === undefined) return 'settled'
  await harness.abortTask(task, context)
  return 'aborted'
}
