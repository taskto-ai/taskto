import { type FormEvent, useRef, useState } from 'react'
import { api, type Comment } from '../api'
import { useRequestError } from '../connection'
import { useFormat, useT } from '../i18n'
import { Markdown } from '../markdown'
import { mentionNames, mentionOf } from '../mentions'
import { AgentDot } from '../ui/AgentDot'
import { Avatar } from '../ui/Avatar'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Heading } from '../ui/Heading'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Textarea } from '../ui/Textarea'
import { useDraft } from './drafts'
import type { Person } from './people'
import { authorLabel } from './text'

export function Thread({ comments }: { comments: Comment[] }) {
  const t = useT()
  const f = useFormat()
  return (
    <section className="ui-board-section" aria-label={t('boards.comments')}>
      <Heading level={3} size="subsection">
        {t('boards.comments')}
      </Heading>
      {comments.length === 0 && <p className="ui-board-muted">{t('boards.noComments')}</p>}
      <ol className="ui-board-thread">
        {comments.map((c) => (
          <li key={c.id} className="ui-board-comment">
            <span className="ui-board-comment-who">
              {c.author?.agent ? <AgentDot /> : <Avatar size="sm" name={authorLabel(t, c.author)} decorative />}
            </span>
            <div className="ui-board-comment-body">
              <p className="ui-board-comment-head">
                <Details
                  items={[
                    <strong key="who">{authorLabel(t, c.author)}</strong>,
                    <time key="when" dateTime={c.created_at} title={f.dateTime(c.created_at)}>
                      {f.relative(c.created_at)}
                    </time>,
                  ]}
                />
              </p>
              <Markdown text={c.body} mentions={mentionNames(c.mentions, t('boards.mentionUnknown'))} />
            </div>
          </li>
        ))}
      </ol>
    </section>
  )
}

export function Composer({
  url,
  people,
  onAdded,
}: {
  url: string
  people: Person[] | undefined
  onAdded: (c: Comment) => void
}) {
  const [body, setBody] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError, clearError] = useRequestError()
  const t = useT()
  const field = useRef<HTMLTextAreaElement>(null)
  const form = useRef<HTMLFormElement>(null)
  useDraft(body.trim() !== '')
  const mention = (who: Person) => {
    const at = field.current
    const start = at?.selectionStart ?? body.length
    const end = at?.selectionEnd ?? start
    const before = body.slice(0, start)
    const token = `${before && !/\s$/.test(before) ? ' ' : ''}${mentionOf(who)} `
    setBody(before + token + body.slice(end))
    const caret = before.length + token.length
    requestAnimationFrame(() => {
      at?.focus()
      at?.setSelectionRange(caret, caret)
    })
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    clearError()
    try {
      onAdded(await api<Comment>(url, { method: 'POST', body: { body } }))
      setBody('')
      const now = document.activeElement
      if (!now || now === document.body || form.current?.contains(now)) field.current?.focus()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form ref={form} className="ui-board-composer" aria-label={t('boards.newComment')} onSubmit={submit}>
      <Textarea
        ref={field}
        aria-label={t('boards.commentField')}
        placeholder={t('boards.commentPlaceholder')}
        rows={2}
        value={body}
        invalid={Boolean(error)}
        onChange={(e) => setBody(e.target.value)}
      />
      {error && (
        <p role="alert" className="ui-board-error">
          {error}
        </p>
      )}
      <div className="ui-board-actions">
        {people && people.length > 0 && (
          <Menu align="start">
            <MenuButton size="sm" icon="at" label={t('boards.mention')} disabled={busy} />
            <MenuList>
              {people.map((p) => (
                <MenuItem key={p.id} onSelect={() => mention(p)}>
                  <span className="ui-board-value">
                    <Avatar size="sm" name={p.name} decorative />
                    {p.name}
                  </span>
                </MenuItem>
              ))}
            </MenuList>
          </Menu>
        )}
        <Button type="submit" size="sm" loading={busy} disabled={!body.trim()} className="ui-board-send">
          {t('boards.commentSubmit')}
        </Button>
      </div>
    </form>
  )
}
