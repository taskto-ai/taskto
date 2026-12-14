import { type FormEvent, useContext, useEffect, useId, useRef, useState } from 'react'
import { api, errorText, type SpaceMember } from '../api'
import type { DoccommentsThread, DocumentCommentList } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Markdown } from '../markdown'
import { mentionNames, mentionOf } from '../mentions'
import { sessionUser } from '../session'
import { Button } from '../ui/Button'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Drawer } from '../ui/Drawer'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Textarea } from '../ui/Textarea'
import { GuardContext } from './guard'

export function DocumentComments({
  base,
  path,
  canWrite,
  archived,
  open,
  onClose,
}: {
  base: string
  path: string
  canWrite: boolean
  archived: boolean
  open: boolean
  onClose: () => void
}) {
  const t = useT()
  const guard = useContext(GuardContext)
  const id = useId()
  const [drafts, setDrafts] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const query = `?path=${encodeURIComponent(path)}`
  const root = `${base}/document-comments`
  const list = useLoad(
    () => (open ? api<DocumentCommentList>(root + query) : Promise.resolve(undefined)),
    [root, query, open],
  )
  const people = useLoad(
    () => (open ? api<{ members: SpaceMember[] }>(`${base}/members`).then((r) => r.members) : Promise.resolve([])),
    [base, open],
  )
  const dirty = Object.values(drafts).some((body) => body.trim())
  useEffect(() => {
    guard.report(id, dirty, busy)
  }, [guard.report, id, dirty, busy])
  useEffect(() => () => guard.dispose(id), [guard.dispose, id])
  const change = (key: string, body: string) => setDrafts((d) => ({ ...d, [key]: body }))
  const send = async (key: string, endpoint: string, body: object, method = 'POST') => {
    const posted = method === 'POST' ? drafts[key] : undefined
    setBusy(true)
    setError(null)
    try {
      await api(endpoint + query, { method, body })
      if (posted !== undefined) {
        setDrafts((current) => (current[key] === posted ? { ...current, [key]: '' } : current))
      }
      list.reload()
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <Drawer open={open} onClose={onClose} title={t('knowledge.comments.title')}>
        {list.error && (
          <Notice
            tone="danger"
            action={
              <Button size="sm" onClick={list.reload}>
                {t('app.tryAgain')}
              </Button>
            }
          >
            {list.error}
          </Notice>
        )}
        {error && <Notice tone="danger">{error}</Notice>}
        {!list.data && !list.error && <p role="status">{t('knowledge.comments.loading')}</p>}
        {list.data?.threads.length === 0 && <p className="kb-comments-muted">{t('knowledge.comments.empty')}</p>}
        {list.data?.threads.map((thread) => (
          <Thread
            key={thread.id}
            thread={thread}
            canResolve={canWrite || (thread.author_id !== null && thread.author_id === sessionUser())}
            archived={archived}
            busy={busy}
            people={people.data ?? []}
            draft={drafts[String(thread.id)] ?? ''}
            onDraft={(body) => change(String(thread.id), body)}
            onReply={() => send(String(thread.id), `${root}/${thread.id}/replies`, { body: drafts[String(thread.id)] })}
            onResolve={() => send('', `${root}/${thread.id}`, { resolved: !thread.resolved }, 'PATCH')}
          />
        ))}
        {!archived && (
          <Composer
            label={t('knowledge.comments.new')}
            value={drafts.new ?? ''}
            onChange={(body) => change('new', body)}
            people={people.data ?? []}
            busy={busy}
            onSubmit={() => send('new', root, { body: drafts.new })}
          />
        )}
        {archived && <p className="kb-comments-muted">{t('knowledge.comments.archived')}</p>}
      </Drawer>
      <ConfirmDialog
        open={guard.asking !== null}
        title={t('knowledge.comments.discardTitle')}
        confirmLabel={t('knowledge.comments.discard')}
        cancelLabel={t('knowledge.comments.keep')}
        tone="danger"
        onConfirm={guard.discard}
        onCancel={guard.keep}
      >
        {t('knowledge.comments.discardQuestion')}
      </ConfirmDialog>
    </>
  )
}

function Thread({
  thread,
  canResolve,
  archived,
  busy,
  people,
  draft,
  onDraft,
  onReply,
  onResolve,
}: {
  thread: DoccommentsThread
  canResolve: boolean
  archived: boolean
  busy: boolean
  people: SpaceMember[]
  draft: string
  onDraft: (s: string) => void
  onReply: () => void
  onResolve: () => void
}) {
  const t = useT()
  const f = useFormat()
  return (
    <section
      className="kb-comment-thread"
      aria-label={t(thread.resolved ? 'knowledge.comments.resolved' : 'knowledge.comments.open')}
    >
      <div className="kb-comment-status">
        <span>{t(thread.resolved ? 'knowledge.comments.resolved' : 'knowledge.comments.open')}</span>
        {canResolve && !archived && (
          <Button size="sm" variant="ghost" disabled={busy} onClick={onResolve}>
            {t(thread.resolved ? 'knowledge.comments.reopen' : 'knowledge.comments.resolve')}
          </Button>
        )}
      </div>
      <ol className="kb-comment-list">
        {thread.comments.map((c) => (
          <li key={c.id}>
            <p className="kb-comment-author">
              <Details
                items={[
                  <strong key="who">{c.author_name || t('boards.mentionUnknown')}</strong>,
                  <time key="when" dateTime={c.created_at} title={f.dateTime(c.created_at)}>
                    {f.relative(c.created_at)}
                  </time>,
                ]}
              />
            </p>
            <Markdown text={c.body} mentions={mentionNames(people, t('boards.mentionUnknown'))} />
          </li>
        ))}
      </ol>
      {!archived && (
        <Composer
          label={t('knowledge.comments.reply')}
          value={draft}
          onChange={onDraft}
          people={people}
          busy={busy}
          onSubmit={onReply}
        />
      )}
    </section>
  )
}

function Composer({
  label,
  value,
  onChange,
  people,
  busy,
  onSubmit,
}: {
  label: string
  value: string
  onChange: (s: string) => void
  people: SpaceMember[]
  busy: boolean
  onSubmit: () => void
}) {
  const t = useT()
  const field = useRef<HTMLTextAreaElement>(null)
  const mention = (person: SpaceMember) => {
    const el = field.current
    const start = el?.selectionStart ?? value.length
    const end = el?.selectionEnd ?? start
    const before = value.slice(0, start)
    const token = `${before && !/\s$/.test(before) ? ' ' : ''}${mentionOf(person)} `
    onChange(before + token + value.slice(end))
    requestAnimationFrame(() => {
      el?.focus()
      el?.setSelectionRange(before.length + token.length, before.length + token.length)
    })
  }
  const submit = (event: FormEvent) => {
    event.preventDefault()
    if (!busy && value.trim()) onSubmit()
  }
  return (
    <form className="kb-comment-compose" aria-label={label} onSubmit={submit}>
      <Textarea ref={field} aria-label={label} rows={2} value={value} onChange={(e) => onChange(e.target.value)} />
      <div className="kb-comment-actions">
        {people.length > 0 && (
          <Menu align="start">
            <MenuButton size="sm" icon="at" label={t('boards.mention')} disabled={busy} />
            <MenuList>
              {people.map((p) => (
                <MenuItem key={p.id} onSelect={() => mention(p)}>
                  {p.name}
                </MenuItem>
              ))}
            </MenuList>
          </Menu>
        )}
        <Button type="submit" size="sm" loading={busy} disabled={!value.trim()}>
          {t('knowledge.comments.send')}
        </Button>
      </div>
    </form>
  )
}
