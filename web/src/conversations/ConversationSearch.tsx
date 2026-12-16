import { type KeyboardEvent, useEffect, useState } from 'react'
import { ACCESS_LOST, api, type ConversationListItem, errorText, forAccount, ws } from '../api'
import type { SharedSearchPage } from '../api.gen'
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

const RECHECK_MS = 3000

type Props = { workspace: number; shared: boolean; close: () => void; open: (href: string) => void }

export function ConversationSearch(props: Props) {
  const t = useT()
  const [draft, setDraft] = useState('')
  const [query, setQuery] = useState('')
  const [cursor, setCursor] = useState(0)
  const [serial, setSerial] = useState(0)
  const { close, shared } = props
  const Results = shared ? SharedResults : PersonalResults
  useEffect(() => onSessionChange(close), [close])
  return (
    <Dialog
      open
      onClose={close}
      title={t(shared ? 'conversations.find.sharedTitle' : 'conversations.find.title')}
      description={t(shared ? 'conversations.find.sharedHelp' : 'conversations.find.help')}
    >
      <form
        className="search-box"
        onSubmit={(e) => {
          e.preventDefault()
          setQuery(draft.trim())
          setCursor(0)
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
          cursor={cursor}
          next={(n) => {
            setCursor(n)
            setSerial((s) => s + 1)
          }}
        />
      )}
    </Dialog>
  )
}

type Page = { results: ConversationResult[]; next_offset?: number; incomplete?: boolean }

type ResultsProps = Props & { query: string; cursor: number; next: (n: number) => void }

function SharedResults(props: ResultsProps) {
  const t = useT()
  const { workspace, query, cursor, close } = props
  const [page, setPage] = useState<SharedSearchPage>()
  const [failure, setFailure] = useState<string>()
  const [expired, setExpired] = useState(false)
  useEffect(() => {
    const user = sessionUser()
    if (user === null) {
      close()
      return
    }
    const same = sameLogin()
    const controller = new AbortController()
    const { signal } = controller
    let timer: ReturnType<typeof setTimeout>
    const expire = () => {
      clearTimeout(timer)
      controller.abort()
      setPage(undefined)
      setExpired(true)
    }
    const load = async (version?: string) => {
      const checking = version !== undefined
      timer = setTimeout(expire, checking ? 5000 : 15000)
      try {
        const result = await api<SharedSearchPage>(`${ws(workspace)}/conversations/search-shared`, {
          method: 'POST',
          headers: forAccount(user),
          body: checking ? { before: cursor, check_only: true } : { before: cursor, q: query },
          signal,
        })
        if (signal.aborted) return
        clearTimeout(timer)
        if (!same() || document.hidden || !result.version || (checking && result.version !== version)) {
          expire()
          return
        }
        if (!checking) setPage(result)
        if (checking || result.results.length) timer = setTimeout(() => void load(result.version), RECHECK_MS)
      } catch (err) {
        if (signal.aborted) return
        clearTimeout(timer)
        if (checking) expire()
        else setFailure(errorText(err))
      }
    }
    const hide = () => {
      if (document.hidden) expire()
    }
    document.addEventListener('visibilitychange', hide)
    window.addEventListener('pagehide', expire)
    window.addEventListener(ACCESS_LOST, expire)
    void load()
    return () => {
      clearTimeout(timer)
      controller.abort()
      document.removeEventListener('visibilitychange', hide)
      window.removeEventListener('pagehide', expire)
      window.removeEventListener(ACCESS_LOST, expire)
    }
  }, [workspace, query, cursor, close])
  if (expired) return <Notice>{t('conversations.find.expired')}</Notice>
  if (failure) return <Notice tone="danger">{t('conversations.find.sharedFailed', { error: failure })}</Notice>
  if (!page) return <div role="status">{t('conversations.find.sharedSearching')}</div>
  return <Matches {...props} page={page} more={page.next_before} />
}

function PersonalResults(props: ResultsProps) {
  const { workspace, query, cursor: offset } = props
  const t = useT()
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
  return <Matches {...props} page={page.data} more={page.data.next_offset} />
}

function Matches({
  workspace,
  shared,
  cursor,
  next,
  close,
  open,
  page,
  more,
}: ResultsProps & { page: Page; more?: number }) {
  const t = useT()
  const f = useFormat()
  const { results, incomplete } = page
  return (
    <>
      {incomplete && (
        <Notice>{t(shared ? 'conversations.find.sharedIncomplete' : 'search.conversations.incomplete')}</Notice>
      )}
      {results.length === 0 && !incomplete && (
        <div role="status">
          {t(shared && (more !== undefined || cursor > 0) ? 'conversations.find.noBatchMatch' : 'search.results.none')}
        </div>
      )}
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
      {cursor > 0 && (
        <Button size="sm" onClick={() => next(0)}>
          {t('conversations.find.first')}
        </Button>
      )}
      {more !== undefined && (
        <Button size="sm" onClick={() => next(more)}>
          {t(shared ? 'conversations.find.older' : 'search.conversations.more')}
        </Button>
      )}
    </>
  )
}
