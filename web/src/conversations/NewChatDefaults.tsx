import { useEffect, useRef, useState } from 'react'
import type { ChatPreferences, CliPermission, Conversation } from '../api'
import { type ChatPreferencesChange, keepForNewChats, useChatPreferences } from '../chatPreferences'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { type ConfirmOptions, useConfirm } from '../ui/ConfirmDialog'
import { MenuGroup, MenuItem, MenuSeparator } from '../ui/Menu'
import { Notice } from '../ui/Notice'

export function UseForNewChats({
  workspace,
  name,
  change,
  used,
}: {
  workspace: number
  name: string
  change: ChatPreferencesChange
  used: (preferences: ChatPreferences) => boolean
}) {
  const t = useT()
  const { data } = useChatPreferences(workspace)
  const already = data !== undefined && used(data)
  return (
    <div className="ui-chat-default" role="none">
      <MenuItem
        checkbox
        checked={already}
        disabled={already}
        description={name}
        onSelect={() => void keepForNewChats(workspace, change, t('conversations.defaults.saved', { name }))}
      >
        {t('conversations.defaults.use')}
      </MenuItem>
    </div>
  )
}

export function DefaultAgent({ workspace, agent }: { workspace: number; agent: { id: number | null; title: string } }) {
  const t = useT()
  const { data } = useChatPreferences(workspace)
  const [busy, setBusy] = useState(false)
  const saving = useRef(false)
  const said = useRef<HTMLParagraphElement>(null)
  const used = data?.agent_id === agent.id
  useEffect(() => {
    if (!used || !saving.current) return
    const focused = document.activeElement
    if (!focused || focused === document.body) said.current?.focus()
  }, [used])
  if (!data) return null
  if (used)
    return (
      <p ref={said} tabIndex={-1} className="ui-chat-default-agent">
        {t('conversations.defaults.used', { name: agent.title })}
      </p>
    )
  const save = async () => {
    saving.current = true
    setBusy(true)
    await keepForNewChats(workspace, { agent_id: agent.id }, t('conversations.defaults.saved', { name: agent.title }))
    saving.current = false
    setBusy(false)
  }
  return (
    <div className="ui-chat-default-agent">
      <span>{agent.title}</span>
      <Button size="sm" loading={busy} onClick={save}>
        {t('conversations.defaults.use')}
      </Button>
    </div>
  )
}

export function useAllowAllQuestion(): ConfirmOptions {
  const t = useT()
  return {
    title: t('conversations.defaults.allowTitle'),
    body: t('conversations.defaults.allowConfirm'),
    confirmLabel: t('conversations.defaults.allowButton'),
    tone: 'danger',
  }
}

export function useDefaultPermission(workspace: number) {
  const t = useT()
  const question = useAllowAllQuestion()
  const [dialog, confirm] = useConfirm()
  const save = async (permission: CliPermission) => {
    if (permission === 'allow_all' && !(await confirm(question))) return
    await keepForNewChats(
      workspace,
      { cli_permissions: permission },
      t(permission === 'allow_all' ? 'conversations.defaults.savedAllow' : 'conversations.defaults.savedAsk'),
    )
  }
  return { dialog, save }
}

export function DefaultPermissionItems({
  workspace,
  onSave,
}: {
  workspace: number
  onSave: (permission: CliPermission) => void
}) {
  const t = useT()
  const { data } = useChatPreferences(workspace)
  if (!data) return null
  const now = data.cli_permissions
  return (
    <>
      <MenuSeparator />
      <MenuGroup label={t('conversations.defaults.use')}>
        <MenuItem checked={now === 'ask'} disabled={now === 'ask'} onSelect={() => onSave('ask')}>
          {t('conversations.defaults.newAsk')}
        </MenuItem>
        <MenuItem checked={now === 'allow_all'} disabled={now === 'allow_all'} onSelect={() => onSave('allow_all')}>
          {t('conversations.defaults.newAllow')}
        </MenuItem>
      </MenuGroup>
    </>
  )
}

export const AGENT_NOTES = ['agent_unavailable']
export const MODEL_NOTES = ['model_unavailable', 'model_denied', 'model_unreadable']
export const PERMISSION_NOTES = ['permission_denied', 'permission_unreadable']

export const notesOf = (chat?: Conversation) =>
  chat?.cli_permissions === 'allow_all'
    ? chat.start_notes?.filter((note) => !PERMISSION_NOTES.includes(note))
    : chat?.start_notes

export function DefaultNotes({
  notes = [],
  workspace,
  linked = true,
}: {
  notes?: string[]
  workspace: number
  linked?: boolean
}) {
  const t = useT()
  const text = (note: string) => {
    switch (note) {
      case 'agent_unavailable':
        return t('conversations.defaults.notes.agent_unavailable')
      case 'model_unavailable':
        return t('conversations.defaults.notes.model_unavailable')
      case 'model_denied':
        return t('conversations.defaults.notes.model_denied')
      case 'model_unreadable':
        return t('conversations.defaults.notes.model_unreadable')
      case 'permission_denied':
        return t('conversations.defaults.notes.permission_denied')
      case 'permission_unreadable':
        return t('conversations.defaults.notes.permission_unreadable')
    }
  }
  const said = notes.flatMap((note) => text(note) ?? [])
  if (said.length === 0) return null
  return (
    <Notice
      tone="info"
      action={
        linked && (
          <Link href={routePath({ workspace, section: 'settings', item: 'chat-defaults' })}>
            {t('settings.chatDefaults.title')}
          </Link>
        )
      }
    >
      {said.map((line) => (
        <p key={line}>{line}</p>
      ))}
    </Notice>
  )
}
