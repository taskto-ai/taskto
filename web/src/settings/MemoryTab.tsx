import { type FormEvent, useId, useRef, useState } from 'react'
import { api, ws } from '../api'
import type { Memory, MemoryNote } from '../api.gen'
import { noteDraft } from '../conversations/MemoryProposal'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Switch } from '../ui/Switch'
import { Textarea } from '../ui/Textarea'
import { toast } from '../ui/Toast'
import { Alert, Empty, Loading, Section, SettingsTab, useAction } from './parts'
import './Memory.css'

export function MemoryTab({ workspace }: { workspace: number }) {
  const t = useT()
  const path = `${ws(workspace)}/memory`
  const loaded = useLoad(() => api<Memory>(path), [path])
  const action = useAction()
  const [changed, setChanged] = useState<Memory | null>(null)
  const [editing, setEditing] = useState<MemoryNote | null>(null)
  const [dialog, confirm] = useConfirm()
  const heading = useRef<HTMLHeadingElement>(null)
  const memory = changed ?? loaded.data

  const change = async (method: 'PUT' | 'DELETE', at: string, body?: Record<string, unknown>) => {
    const done = await action.run(async () => setChanged(await api<Memory>(at, { method, body })))
    if (!done) {
      setChanged(null)
      loaded.reload()
    }
    return done
  }
  const turn = (enabled: boolean) => change('PUT', path, { enabled })
  const remove = async (note: MemoryNote) => {
    const yes = await confirm({
      title: t('settings.memory.deleteTitle'),
      body: (
        <>
          <p className="memory-quote" dir="auto">
            {note.text}
          </p>
          <p>{t('settings.memory.deleteBody')}</p>
        </>
      ),
      tone: 'danger',
      confirmLabel: t('settings.memory.delete'),
    })
    if (!yes || !(await change('DELETE', `${path}/notes/${note.id}?version=${note.version}`))) return
    toast({ message: t('settings.memory.deleted'), tone: 'success' })
    heading.current?.focus()
  }
  const removeAll = async () => {
    const yes = await confirm({
      title: t('settings.memory.deleteAllTitle'),
      body: t('settings.memory.deleteBody'),
      tone: 'danger',
      confirmLabel: t('settings.memory.deleteAll'),
    })
    if (!yes || !(await change('DELETE', `${path}/notes`))) return
    toast({ message: t('settings.memory.deletedAll'), tone: 'success' })
    heading.current?.focus()
  }

  return (
    <SettingsTab title={t('settings.memory.title')} help={t('settings.memory.help')}>
      <Alert error={editing ? null : (action.error ?? loaded.error)} />
      {!memory && !loaded.error && <Loading />}
      {memory && (
        <>
          <Panel plain className="settings-panel-body">
            <Switch
              label={t('settings.memory.switch')}
              checked={memory.enabled}
              disabled={action.busy}
              onChange={(e) => void turn(e.target.checked)}
            />
            <p className="settings-muted">{t('settings.memory.how')}</p>
            <p className="settings-muted">{t('settings.memory.sharing')}</p>
            <p className="settings-muted">{t('settings.memory.secrets')}</p>
          </Panel>
          <Section
            title={t('settings.memory.notes')}
            headingRef={heading}
            help={
              memory.notes.length > 0 && !memory.enabled
                ? t('settings.memory.offKept')
                : t('settings.memory.count', { count: memory.notes.length, max: memory.max_notes })
            }
            actions={
              memory.notes.length > 0 && (
                <Button size="sm" disabled={action.busy} onClick={() => void removeAll()}>
                  {t('settings.memory.deleteAll')}
                </Button>
              )
            }
          >
            {memory.notes.length === 0 ? (
              <Empty title={t('settings.memory.empty')} />
            ) : (
              <Panel>
                <Rows label={t('settings.memory.notes')}>
                  {memory.notes.map((note) => (
                    <NoteRow
                      key={note.id}
                      workspace={workspace}
                      note={note}
                      busy={action.busy}
                      onEdit={() => setEditing(note)}
                      onDelete={() => void remove(note)}
                    />
                  ))}
                </Rows>
              </Panel>
            )}
          </Section>
        </>
      )}
      {editing && memory && (
        <EditNote
          note={editing}
          max={memory.max_text}
          busy={action.busy}
          error={action.error}
          onClose={() => setEditing(null)}
          onSave={async (text) => {
            if (!(await change('PUT', `${path}/notes/${editing.id}`, { text, version: editing.version }))) return
            setEditing(null)
            toast({ message: t('settings.memory.saved'), tone: 'success' })
          }}
        />
      )}
      {dialog}
    </SettingsTab>
  )
}

function NoteRow({
  workspace,
  note,
  busy,
  onEdit,
  onDelete,
}: {
  workspace: number
  note: MemoryNote
  busy: boolean
  onEdit: () => void
  onDelete: () => void
}) {
  const t = useT()
  const f = useFormat()
  const chat = note.conversation
  return (
    <Row
      actionsBelow
      title={
        <span className="memory-note" dir="auto">
          {note.text}
        </span>
      }
      detail={
        <Details>
          {f.date(note.created_at)}
          {chat ? (
            <Link href={routePath({ workspace, section: 'conversations', item: String(chat.id) })}>
              <bdi>{chat.title || t('settings.memory.untitled')}</bdi>
            </Link>
          ) : (
            t('settings.memory.chatGone')
          )}
          {note.agent &&
            (note.agent.title
              ? t('settings.memory.onlyAgent', { agent: note.agent.title })
              : t('settings.memory.onlyOneAgent'))}
        </Details>
      }
      actions={
        <>
          <Button
            size="sm"
            disabled={busy}
            onClick={onEdit}
            aria-label={t('common.labelFor', { label: t('settings.memory.edit'), name: note.text })}
          >
            {t('settings.memory.edit')}
          </Button>
          <Button
            size="sm"
            disabled={busy}
            onClick={onDelete}
            aria-label={t('common.labelFor', { label: t('settings.memory.delete'), name: note.text })}
          >
            {t('settings.memory.delete')}
          </Button>
        </>
      }
    />
  )
}

function EditNote({
  note,
  max,
  busy,
  error,
  onClose,
  onSave,
}: {
  note: MemoryNote
  max: number
  busy: boolean
  error: string | null
  onClose: () => void
  onSave: (text: string) => Promise<void>
}) {
  const t = useT()
  const form = useId()
  const [text, setText] = useState(note.text)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void onSave(text)
  }
  return (
    <Dialog
      open
      onClose={onClose}
      title={t('settings.memory.editTitle')}
      description={t('settings.memory.editHelp')}
      actions={
        <>
          <Button onClick={onClose} disabled={busy}>
            {t('common.cancel')}
          </Button>
          <Button
            type="submit"
            form={form}
            variant="primary"
            loading={busy}
            disabled={text.trim() === '' || text === note.text}
          >
            {t('settings.memory.save')}
          </Button>
        </>
      }
    >
      <form id={form} className="settings-form" onSubmit={submit}>
        <Field label={t('settings.memory.note')}>
          <Textarea
            dir="auto"
            rows={4}
            required
            value={text}
            onChange={(e) => setText(noteDraft(e.target.value, max))}
          />
        </Field>
        <Alert error={error} />
      </form>
    </Dialog>
  )
}
