import type { ChatMessage, ToolUse } from './transcript'

export type StepRuns = { steps: Map<string, ToolUse[]>; newest?: string }

export function stepRuns(
  messages: ChatMessage[],
  opens: (key: string) => boolean,
  closes: (key: string) => boolean,
): StepRuns {
  const steps = new Map<string, ToolUse[]>()
  let host: ChatMessage | undefined
  for (const m of messages) {
    if (m.role !== 'assistant') {
      host = undefined
      continue
    }
    if (!host || m.text || m.copied !== host.copied || opens(m.key)) {
      host = m
      steps.set(m.key, [...m.tools])
    } else {
      steps.get(host.key)?.push(...m.tools)
      steps.set(m.key, [])
    }
    if (m.error || m.stopped || closes(m.key)) host = undefined
  }
  return host ? { steps, newest: host.key } : { steps }
}
