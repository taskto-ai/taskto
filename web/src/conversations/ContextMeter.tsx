import { useEffect, useRef, useState } from 'react'
import { api, type CliName } from '../api'
import { useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Tooltip } from '../ui/Tooltip'
import './ContextMeter.css'
import type { ModelProvider, ModelRef } from './ModelPicker'
import { type ChatMessage, type LastCall, mergeTurns, parseTurns, type TurnMetrics } from './transcript'

export type Engine = CliName | 'pi'

export const NEARLY_FULL = 0.9

export function contextTokens(call: LastCall | undefined, engine: Engine | null): number | null {
  if (!call) return null
  switch (engine) {
    case 'pi':
    case 'claude':
      return call.input_tokens + call.cache_read_tokens + call.cache_write_tokens
    case 'codex':
      return call.input_tokens
    default:
      return null
  }
}

export function contextWindowOf(providers: ModelProvider[] | undefined, model: ModelRef | undefined) {
  if (!providers || !model) return undefined
  const owner = providers.find((p) => p.provider === model.provider)
  const entry =
    owner?.models.find((m) => m.id === model.model_id) ?? owner?.listed?.find((m) => m.id === model.model_id)
  const window = entry?.context_window
  return typeof window === 'number' && Number.isFinite(window) && window > 0 ? window : undefined
}

export function engineOfLastTurn(messages: ChatMessage[], running: boolean): Engine | null {
  const settled = running
    ? messages.slice(
        0,
        messages.findLastIndex((m) => m.role === 'user'),
      )
    : messages
  const answered = settled.findLastIndex((m) => m.role === 'assistant' && !m.pending)
  if (answered < 0) return null
  const from = settled.slice(0, answered + 1).findLastIndex((m) => m.role === 'user')
  if (from < 0) return null
  const next = settled.slice(answered + 1).findIndex((m) => m.role === 'user')
  const turn = settled.slice(from, next < 0 ? settled.length : answered + 1 + next)
  return turn.flatMap((m) => m.tools).find((tool) => tool.cli)?.cli ?? 'pi'
}

function useLatestTurn(base: string, settledAt: number | null, engine: Engine | null) {
  const [kept, setKept] = useState<{ base: string; turn: TurnMetrics; engine: Engine | null } | null>(null)
  const current = useRef(engine)
  useEffect(() => {
    current.current = engine
  })
  useEffect(() => {
    if (settledAt === null) return
    let live = true
    api<{ turns?: unknown }>(`${base}/entries`).then(
      (page) => {
        const turn = mergeTurns([], parseTurns(page?.turns)).at(-1)
        if (live && turn) setKept({ base, turn, engine: current.current })
      },
      () => {},
    )
    return () => {
      live = false
    }
  }, [base, settledAt])
  return kept?.base === base ? kept : null
}

export function ContextMeter({
  base,
  running,
  lastEntry,
  engine,
  window,
}: {
  base: string
  running: boolean
  lastEntry: number | undefined
  engine: Engine | null
  window: number | undefined
}) {
  const t = useT()
  const f = useFormat()
  const kept = useLatestTurn(base, running ? null : (lastEntry ?? 0), engine)
  const turn = kept?.turn
  const counted = turn ? contextTokens(turn.last_call, kept.engine) : null
  if (!turn || counted === null || window === undefined) return null
  const used = Math.min(counted, window)
  const ratio = used / window
  const percent = f.number(ratio, { style: 'percent', maximumFractionDigits: 0 })
  const numbers = {
    percent,
    used: f.number(used),
    window: f.number(window),
    cached: f.number(Math.min(turn.last_call?.cache_read_tokens ?? 0, used)),
  }
  return (
    <Tooltip content={t('conversations.context.details', numbers)}>
      <Button
        size="sm"
        variant="ghost"
        className="ui-chat-toolbar-chip ui-chat-context"
        aria-label={t('conversations.context.label', { percent })}
        data-nearly-full={ratio >= NEARLY_FULL || undefined}
      >
        <span className="ui-chat-context-body">
          <svg className="ui-chat-context-ring" viewBox="0 0 20 20" aria-hidden="true" focusable="false">
            <circle className="ui-chat-context-track" cx="10" cy="10" r="8" pathLength="100" />
            <circle
              className="ui-chat-context-fill"
              cx="10"
              cy="10"
              r="8"
              pathLength="100"
              strokeDasharray={`${ratio * 100} 100`}
            />
          </svg>
          <span aria-hidden="true">{percent}</span>
        </span>
      </Button>
    </Tooltip>
  )
}
