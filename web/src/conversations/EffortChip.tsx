import { useEffect, useId, useRef, useState } from 'react'
import { api, type Conversation, type Effort, errorText, type ModelRef } from '../api'
import { useT } from '../i18n'
import { useChanged } from '../memo'
import { sameLogin } from '../session'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { UseForNewChats } from './NewChatDefaults'
import { EffortMark } from './ToolbarMark'

export const EFFORTS: readonly Effort[] = ['low', 'medium', 'high']

type Offered = { provider: string; models: { id: string; effort?: boolean }[] }

export function effortSupported(providers: Offered[] | undefined, model: ModelRef | undefined): boolean {
  if (!providers || !model) return false
  const owner = providers.find((p) => p.provider === model.provider)
  return owner?.models.find((m) => m.id === model.model_id)?.effort === true
}

export function EffortChip({
  conversation,
  url,
  disabled,
  onChanged,
}: {
  conversation: Conversation
  url: string
  disabled: boolean
  onChanged: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [confirmed, setConfirmed] = useState<{ value: Effort | null; at: number } | null>(null)
  const alive = useRef(true)
  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
    }
  }, [])
  if (useChanged(`${conversation.effort ?? ''}:${conversation.updated_at}`) && confirmed) setConfirmed(null)

  const shown = confirmed && Date.parse(conversation.updated_at) < confirmed.at ? confirmed : null
  const current = shown ? shown.value : (conversation.effort ?? null)
  const set = async (effort: Effort | null) => {
    if (busy || effort === current) return
    const same = sameLogin()
    setBusy(true)
    setError(null)
    try {
      const reply = await api<Conversation>(url, { method: 'PATCH', body: { effort: effort ?? 'default' } })
      if (!alive.current || !same()) return
      setConfirmed({ value: reply.effort ?? null, at: Date.parse(reply.updated_at) })
      onChanged()
    } catch (e) {
      if (alive.current && same()) setError(errorText(e))
    } finally {
      if (alive.current && same()) setBusy(false)
    }
  }
  return (
    <div className="ui-chat-effort">
      <EffortMenu
        workspace={conversation.workspace_id}
        current={current}
        busy={busy}
        disabled={disabled}
        onPick={set}
      />
      {error && (
        <span role="alert" className="ui-chat-effort-note" data-tone="danger">
          {error}
        </span>
      )}
    </div>
  )
}

export function EffortMenu({
  workspace,
  current,
  busy = false,
  disabled,
  onPick,
}: {
  workspace: number
  current: Effort | null
  busy?: boolean
  disabled: boolean
  onPick: (effort: Effort | null) => void
}) {
  const t = useT()
  const helpId = useId()
  const name = (effort: Effort | null) => {
    switch (effort) {
      case 'low':
        return t('conversations.effort.low')
      case 'medium':
        return t('conversations.effort.medium')
      case 'high':
        return t('conversations.effort.high')
      default:
        return t('conversations.effort.unset')
    }
  }
  const option = (effort: Effort | null) => {
    switch (effort) {
      case 'low':
        return t('conversations.effort.optionLow')
      case 'medium':
        return t('conversations.effort.optionMedium')
      case 'high':
        return t('conversations.effort.optionHigh')
      default:
        return t('conversations.effort.optionDefault')
    }
  }
  return (
    <Menu align="start">
      <MenuButton
        size="sm"
        className="ui-chat-toolbar-chip"
        data-effort={current ?? 'default'}
        label={t('conversations.effort.label')}
        mark={<EffortMark effort={current} />}
        disabled={disabled}
        aria-busy={busy || undefined}
      >
        {current ? option(current) : name(null)}
      </MenuButton>
      <MenuList>
        <p id={helpId} className="ui-chat-model-help">
          {t('conversations.effort.note')}
        </p>
        {[null, ...EFFORTS].map((effort) => (
          <MenuItem
            key={effort ?? 'default'}
            describedBy={helpId}
            checked={effort === current}
            onSelect={() => onPick(effort)}
          >
            {option(effort)}
          </MenuItem>
        ))}
        <UseForNewChats
          workspace={workspace}
          name={name(current)}
          change={{ effort: current }}
          used={(preferences) => preferences.effort === current}
        />
      </MenuList>
    </Menu>
  )
}
