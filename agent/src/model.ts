import type { createModels } from '@earendil-works/pi-ai/models'
import { fauxAssistantMessage, fauxProvider, fauxText, fauxToolCall } from '@earendil-works/pi-ai/providers/faux'

import { testHooks } from './test-hooks.js'

export const SCRIPT_MODEL_ID = 'script-1'

export const TOKENS_PER_SECOND_ENV = 'TASKTO_AGENT_SCRIPT_TOKENS_PER_SECOND'
const DEFAULT_TOKENS_PER_SECOND = 40

export function tokensPerSecond(env: NodeJS.ProcessEnv = process.env): number {
  const set = env[TOKENS_PER_SECOND_ENV]?.trim()
  if (!set) return DEFAULT_TOKENS_PER_SECOND
  const value = Number(set)
  return Number.isFinite(value) && value >= 0 ? value : DEFAULT_TOKENS_PER_SECOND
}

type Message = { role: string; content?: unknown; toolName?: string; sections?: Record<string, string> }

function textOf(content: unknown): string {
  if (typeof content === 'string') return content
  if (!Array.isArray(content)) return ''
  return content
    .filter((part): part is { type: 'text'; text: string } => part?.type === 'text')
    .map((part) => part.text)
    .join('')
}

const FAIL_AFTER_TOOL = /^fail-after-tool:(?<on>[a-z0-9-]+);(?<then>.*)$/s

export function installScriptModel(models: ReturnType<typeof createModels>, provider: string): void {
  const faux = fauxProvider({
    provider,
    models: [{ id: SCRIPT_MODEL_ID }],
    tokensPerSecond: tokensPerSecond(),
  })
  const answer = (context: { messages: Message[] }) => {
    const last = context.messages.findLast((m) => m.role !== 'system')
    const failure = (on: string | undefined) =>
      on === provider
        ? fauxAssistantMessage([], { stopReason: 'error', errorMessage: 'rate limit reached' })
        : undefined
    if (last?.role === 'toolResult') {
      const request = textOf(context.messages.findLast((m) => m.role === 'user')?.content)
      const afterTool = testHooks.scriptFailures ? FAIL_AFTER_TOOL.exec(request.trim())?.groups : undefined
      return (
        failure(afterTool?.on) ?? fauxAssistantMessage(fauxText(`finished ${last.toolName}: ${textOf(last.content)}`))
      )
    }
    const written = textOf(last?.content)
    const failing = testHooks.scriptFailures
      ? /^fail:(?<on>[a-z0-9-]+)(?:;(?<then>.*))?$/s.exec(written.trim())?.groups
      : undefined
    const failingAfterTool = testHooks.scriptFailures ? FAIL_AFTER_TOOL.exec(written.trim())?.groups : undefined
    const refused = failure(failing?.on)
    if (refused) return refused
    const text = failing?.then ?? failingAfterTool?.then ?? written
    if (testHooks.scriptFailures && text.startsWith('delegate-many:')) {
      const jobs = JSON.parse(text.slice('delegate-many:'.length)) as Parameters<typeof fauxToolCall>[1][]
      return fauxAssistantMessage(
        jobs.map((job) => fauxToolCall('open_conversation', job)),
        { stopReason: 'toolUse' },
      )
    }
    if (text.trim() === 'system') {
      const sections: Record<string, string> = {}
      for (const m of context.messages) if (m.role === 'system') Object.assign(sections, m.sections)
      return fauxAssistantMessage(fauxText(`system: ${Object.values(sections).join('\n')}`))
    }
    if (text.trim() === 'context') {
      const seen = context.messages.filter((m) => m.role !== 'system').map((m) => `${m.role}=${textOf(m.content)}`)
      return fauxAssistantMessage(fauxText(`context: ${seen.join(' | ')}`))
    }
    const call = /^tool:(?<name>[a-z_]+):(?<ms>\d+)$/.exec(text.trim())?.groups
    if (call?.name && call.ms) {
      return fauxAssistantMessage(fauxToolCall(call.name, { ms: Number(call.ms) }), { stopReason: 'toolUse' })
    }
    const withArgs = /^tool:(?<name>[a-z_]+) (?<args>\{.*\})$/s.exec(text.trim())?.groups
    if (withArgs?.name && withArgs.args) {
      let args: Parameters<typeof fauxToolCall>[1]
      try {
        args = JSON.parse(withArgs.args)
      } catch {
        return fauxAssistantMessage(fauxText(`bad tool arguments: ${withArgs.args}`))
      }
      return fauxAssistantMessage(fauxToolCall(withArgs.name, args), { stopReason: 'toolUse' })
    }
    return fauxAssistantMessage(fauxText(`echo: ${text}`))
  }
  const steps = Array.from({ length: 10_000 }, () => answer)
  faux.setResponses(steps as never)
  models.setProvider(faux.provider)
}
