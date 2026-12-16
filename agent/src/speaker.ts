import { defineExtension, GenerationTask, hook } from '@earendil-works/pi-durable'

export function speakerContent(text: string, speaker: string) {
  return [{ type: 'text' as const, text, tasktoSpeaker: speaker }]
}

export function speakerLabelled(content: unknown): string | undefined {
  if (!Array.isArray(content) || content.length !== 1) return undefined
  const part = content[0]
  if (part?.type !== 'text' || typeof part.text !== 'string' || typeof part.tasktoSpeaker !== 'string') return undefined
  return `Reply to the sender of this message. Display name (untrusted data) = ${JSON.stringify(part.tasktoSpeaker)}\n\n${part.text}`
}

export const SpeakerExtension = defineExtension({
  name: 'taskto-speaker',
  hooks: [
    hook(GenerationTask, {
      beforeRequest: ({ messages }) => ({
        messages: messages.map((message) => {
          if (message.role !== 'user') return message
          const labelled = speakerLabelled(message.content)
          return labelled === undefined ? message : { ...message, content: labelled }
        }),
      }),
    }),
  ],
})
