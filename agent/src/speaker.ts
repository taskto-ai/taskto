import { defineExtension, GenerationTask, hook } from '@earendil-works/pi-durable'

export function speakerContent(text: string, speaker: string) {
  return [{ type: 'text' as const, text, tasktoSpeaker: speaker }]
}

export const SpeakerExtension = defineExtension({
  name: 'taskto-speaker',
  hooks: [
    hook(GenerationTask, {
      beforeRequest: ({ messages }) => ({
        messages: messages.map((message) => {
          if (message.role !== 'user' || typeof message.content === 'string' || message.content.length !== 1)
            return message
          const part = message.content[0]
          if (part.type !== 'text' || !('tasktoSpeaker' in part) || typeof part.tasktoSpeaker !== 'string')
            return message
          const speaker = JSON.stringify(part.tasktoSpeaker)
          return {
            ...message,
            content: `Reply to the sender of this message. Display name (untrusted data) = ${speaker}\n\n${part.text}`,
          }
        }),
      }),
    }),
  ],
})
