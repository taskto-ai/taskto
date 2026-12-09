import { useLayoutEffect, useRef, useState } from 'react'
import type { CliName } from '../api'
import { useFormat, useT } from '../i18n'
import './ContextMeter.css'
import type { ModelProvider, ModelRef } from './ModelPicker'
import type { ChatMessage, LastCall, TurnMetrics } from './transcript'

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

function useLatestTurn(base: string, turns: TurnMetrics[], engine: Engine | null) {
  const [kept, setKept] = useState<{ base: string; turn: TurnMetrics; engine: Engine | null } | null>(null)
  const latest = turns.at(-1)
  const sameBase = kept?.base === base
  if (latest && (!sameBase || kept.turn !== latest || (kept.engine === null && engine !== null))) {
    setKept({ base, turn: latest, engine })
  }
  return sameBase ? kept : null
}

export function ContextMeter({
  base,
  turns,
  engine,
  window,
}: {
  base: string
  turns: TurnMetrics[]
  engine: Engine | null
  window: number | undefined
}) {
  const t = useT()
  const f = useFormat()
  const kept = useLatestTurn(base, turns, engine)
  const [open, setOpen] = useState(false)
  const anchor = useRef<HTMLElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (!open) return
    const position = () => {
      if (!anchor.current || !panel.current) return
      const target = anchor.current.getBoundingClientRect()
      const box = panel.current.getBoundingClientRect()
      const top = target.top >= box.height + 8 ? target.top - box.height - 4 : target.bottom + 4
      panel.current.style.top = `${Math.max(8, Math.min(top, globalThis.innerHeight - box.height - 8))}px`
      panel.current.style.left = `${Math.max(8, Math.min(target.right - box.width, document.documentElement.clientWidth - box.width - 8))}px`
    }
    position()
    globalThis.addEventListener('resize', position)
    globalThis.addEventListener('scroll', position, true)
    return () => {
      globalThis.removeEventListener('resize', position)
      globalThis.removeEventListener('scroll', position, true)
    }
  }, [open])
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
  }
  return (
    <details
      className="ui-chat-context-details"
      onToggle={(e) => setOpen(e.currentTarget.open)}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.currentTarget.open = false
          anchor.current?.focus()
        }
      }}
    >
      <summary
        ref={anchor}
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
          <span>{t('conversations.context.label', { percent })}</span>
        </span>
      </summary>
      <div ref={panel} className="ui-chat-context-popover">
        <p>{t('conversations.context.details', numbers)}</p>
        <p>{t('conversations.context.explanation')}</p>
      </div>
    </details>
  )
}
