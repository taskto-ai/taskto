import { type KeyboardEvent, useEffect, useState } from 'react'
import { api, type ConversationListItem, forAccount, ws } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { routePath } from '../router'
import { type ConversationResult, Snippet } from '../search/Search'
import { onSessionChange, SessionEnded, sameLogin, sessionUser } from '../session'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { IconButton } from '../ui/IconButton'
import { Input } from '../ui/Input'
import { modalOpen } from '../ui/layers'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { isUnread, readSeen, seenKey } from './seen'

type ShortcutActions = {
  workspace: number
  rows: ConversationListItem[] | undefined
  current: number | null
  create: () => void
  search: () => void
  open: (id: number) => void
}

export function listShortcut(e: KeyboardEvent, { workspace, rows, current, create, search, open }: ShortcutActions) {
  if (
    e.defaultPrevented ||
    e.repeat ||
    e.nativeEvent.isComposing ||
    modalOpen() ||
    !e.altKey ||
    !e.shiftKey ||
    e.ctrlKey ||
    e.metaKey
  )
    return
  if (
    e.target instanceof Element &&
    e.target.closest('input:not([type=radio]), textarea, select, [contenteditable], [role=menu]')
  )
    return
  const code = e.code
  if (code === 'KeyN' || code === 'KeyF') {
    e.preventDefault()
    if (code === 'KeyN') create()
    else search()
    return
  }
  if (!rows?.length || (code !== 'ArrowDown' && code !== 'ArrowUp')) return
  const seen = readSeen(seenKey(workspace))
  const step = code === 'ArrowDown' ? 1 : -1
  const start = rows.findIndex((c) => c.id === current)
  let i = start < 0 && step < 0 ? 0 : start
  for (let n = 0; n < rows.length; n++) {
    i = (i + step + rows.length) % rows.length
    const c = rows[i]
    if (c.id !== current && isUnread(seen, c)) {
      e.preventDefault()
      open(c.id)
      return
    }
  }
}

type Props = { workspace: number; close: () => void; open: (href: string) => void }

export function ConversationSearch(props: Props) {
  const t = useT()
  const [draft, setDraft] = useState('')
  const [query, setQuery] = useState('')
  const [offset, setOffset] = useState(0)
  const [serial, setSerial] = useState(0)
  const { close } = props
  useEffect(() => onSessionChange(close), [close])
  return (
    <Dialog open onClose={close} title={t('conversations.find.title')} description={t('conversations.find.help')}>
      <form
        className="search-box"
        onSubmit={(e) => {
          e.preventDefault()
          setQuery(draft.trim())
          setOffset(0)
          setSerial((s) => s + 1)
        }}
      >
        <span className="search-field">
          <Input
            type="search"
            className="search-input"
            aria-label={t('conversations.find.field')}
            value={draft}
            maxLength={500}
            onChange={(e) => {
              setDraft(e.target.value)
              setQuery('')
            }}
          />
          <IconButton type="submit" size="sm" icon="search" label={t('search.box.submit')} disabled={!draft.trim()} />
        </span>
      </form>
      {query && (
        <Results
          key={serial}
          {...props}
          query={query}
          offset={offset}
          next={(n) => {
            setOffset(n)
            setSerial((s) => s + 1)
          }}
        />
      )}
    </Dialog>
  )
}

type Page = { results: ConversationResult[]; next_offset?: number; incomplete?: boolean }

function Results({
  workspace,
  query,
  offset,
  next,
  open,
  close,
}: Props & { query: string; offset: number; next: (n: number) => void }) {
  const t = useT()
  const f = useFormat()
  const page = useLoad(async () => {
    const user = sessionUser()
    if (user === null) throw new SessionEnded()
    const same = sameLogin()
    const url = `${ws(workspace)}/search/conversations?q=${encodeURIComponent(query)}${offset ? `&offset=${offset}` : ''}`
    const result = await api<Page>(url, { headers: forAccount(user) })
    if (!same()) throw new SessionEnded()
    return result
  }, [workspace, query, offset])
  if (page.error) return <Notice tone="danger">{t('search.conversations.failed', { error: page.error })}</Notice>
  if (!page.data) return <div role="status">{t('search.conversations.searching')}</div>
  const { results, incomplete, next_offset } = page.data
  return (
    <>
      {incomplete && <Notice>{t('search.conversations.incomplete')}</Notice>}
      {results.length === 0 && !incomplete && <div role="status">{t('search.results.none')}</div>}
      <Rows label={t('search.conversations.label')}>
        {results.map((c) => (
          <Row
            key={c.conversation_id}
            title={<bdi>{c.title || t('search.conversations.untitled')}</bdi>}
            href={routePath({ workspace, section: 'conversations', item: String(c.conversation_id) })}
            open={(href) => {
              close()
              open(href)
            }}
            detail={
              <>
                <Details
                  items={[
                    c.archived && t('search.conversations.archived'),
                    c.completed && t('search.conversations.completed'),
                    t('search.conversations.updated', { when: f.dateTime(c.updated_at) }),
                  ]}
                />
                <Snippet pieces={c.snippet} />
              </>
            }
          />
        ))}
      </Rows>
      {offset > 0 && (
        <Button size="sm" onClick={() => next(0)}>
          {t('conversations.find.first')}
        </Button>
      )}
      {next_offset !== undefined && (
        <Button size="sm" onClick={() => next(next_offset)}>
          {t('search.conversations.more')}
        </Button>
      )}
    </>
  )
}
