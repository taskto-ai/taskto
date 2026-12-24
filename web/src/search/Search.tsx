import { type FormEvent, startTransition, useRef, useState } from 'react'
import { api, errorText, type Space, ws } from '../api'
import { appPath } from '../apps/route'
import { type Key, type T, useFormat, useT } from '../i18n'
import { docIcon, documentTitle } from '../knowledge/docs'
import { useLoad } from '../load'
import { boardItem, routePath } from '../router'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Details } from '../ui/Details'
import { EmptyState } from '../ui/EmptyState'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Notice as NoticeBox } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { cleanSnippet, isMarkdownPath } from './snippet'
import './search.css'
import { byPlace } from '../byPlace'

export type SearchQuery = { q: string; scope: 'space' | 'workspace' }

export type SearchResult = {
  space_id: number
  space_name: string
  path: string
  title: string
  snippet: { text: string; match?: boolean }[]
  score: number
  match: 'text' | 'semantic' | 'both'
  version: string
  commit: string
}

export type CardResult = {
  space_id: number
  space_name: string
  board_id: number
  board_name: string
  card_id: number
  title: string
  column: 'backlog' | 'todo' | 'doing' | 'review' | 'done' | 'archived'
  snippet: { text: string; match?: boolean }[]
}

type CardPage = { results: CardResult[]; next_offset?: number; incomplete?: boolean }

export type RecordResult = {
  space_id: number
  space_name: string
  app_id: number
  app_name: string
  record_id: number
  snippet: { text: string; match?: boolean }[]
}

type RecordPage = { results: RecordResult[]; next_offset?: number; incomplete?: boolean }

export type ConversationResult = {
  conversation_id: number
  title: string
  archived: boolean
  completed?: boolean
  updated_at: string
  snippet: { text: string; match?: boolean }[]
}

type ConversationPage = { results: ConversationResult[]; next_offset?: number; incomplete?: boolean }

type Notice = { code: string; count?: number }

type SearchPage = {
  results: SearchResult[]
  mode: 'hybrid' | 'fulltext'
  notice?: string
  notices?: Notice[]
  next_offset?: number
}

const NOTICES: Record<string, Key> = {
  embeddings_off: 'search.notice.embeddings_off',
  embeddings_failed: 'search.notice.embeddings_failed',
  egress_refused: 'search.notice.egress_refused',
  no_consent: 'search.notice.no_consent',
  pending: 'search.notice.pending',
  behind: 'search.notice.behind',
  corpus_full: 'search.notice.corpus_full',
}

export function noticeText(t: T, page: Pick<SearchPage, 'notice' | 'notices'>): string | undefined {
  const notices = page.notices ?? []
  if (notices.length === 0 || notices.some((n) => !(n.code in NOTICES))) return page.notice
  return notices.map((n) => t(NOTICES[n.code], { count: n.count ?? 0 })).join(' ')
}

export function SearchBox({
  space,
  emptied,
  onType,
  onSearch,
}: {
  space: Space | undefined
  emptied: number
  onType: (text: string) => void
  onSearch: (query: SearchQuery) => void
}) {
  const [q, setQ] = useState('')
  const [scope, setScope] = useState<SearchQuery['scope']>('space')
  const [lastEmptied, setLastEmptied] = useState(emptied)
  if (lastEmptied !== emptied) {
    setLastEmptied(emptied)
    setQ('')
  }
  const t = useT()
  const everywhere = scope === 'workspace' || !space
  const typed = q.trim() !== ''
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (typed) onSearch({ q: q.trim(), scope: space ? scope : 'workspace' })
  }
  return (
    <search>
      <form className="search-box" onSubmit={submit}>
        <span className="search-field">
          <Input
            type="search"
            className="search-input"
            aria-label={t('search.box.label')}
            placeholder={t(everywhere ? 'search.box.placeholderEverywhere' : 'search.box.placeholder')}
            value={q}
            maxLength={500}
            onChange={(e) => {
              const text = e.target.value
              setQ(text)
              startTransition(() => onType(text))
            }}
          />
          <Icon name="search" size={16} />
        </span>
        <div className="search-scope" data-floating={!typed || undefined}>
          {typed ? (
            <Button type="submit" variant="ghost" size="sm" icon="search" className="search-inside">
              {t('search.box.inside', { q: q.trim() })}
            </Button>
          ) : (
            <p className="search-scope-help">{t(everywhere ? 'search.box.workspaceHelp' : 'search.box.spaceHelp')}</p>
          )}
          {space && (
            <Checkbox
              label={t('search.box.everywhere')}
              checked={scope === 'workspace'}
              onChange={(e) => setScope(e.target.checked ? 'workspace' : 'space')}
            />
          )}
        </div>
      </form>
    </search>
  )
}

export function SearchResults({
  workspace,
  space,
  query,
  onOpen,
  onClose,
}: {
  workspace: number
  space: Space | undefined
  query: SearchQuery
  onOpen: (result: SearchResult) => void
  onClose: () => void
}) {
  const where = query.scope === 'space' && space ? `${ws(workspace)}/spaces/${space.id}` : ws(workspace)
  const q = encodeURIComponent(query.q)
  const url = `${where}/search`
  const cardsUrl = `${where}/search/cards?q=${q}`
  const recordsUrl = `${where}/search/records?q=${q}`
  const conversationsUrl = query.scope === 'workspace' || !space ? `${ws(workspace)}/search/conversations?q=${q}` : null
  return (
    <ResultPages
      key={`${url}?q=${q}`}
      workspace={workspace}
      url={url}
      cardsUrl={cardsUrl}
      recordsUrl={recordsUrl}
      conversationsUrl={conversationsUrl}
      onOpen={onOpen}
      onClose={onClose}
      query={query}
    />
  )
}

function usePages<P extends { next_offset?: number }>(url: string | null, post?: string) {
  const first = useLoad<P | undefined>(() => {
    if (!url) return Promise.resolve(undefined)
    return post === undefined ? api<P>(url) : api<P>(url, { method: 'POST', body: { q: post } })
  }, [url, post])
  const [more, setMore] = useState<P[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const pages = first.data ? [first.data, ...more] : []
  const answered = url === null || first.data !== undefined
  const settled = answered || first.error !== null
  const last = pages.at(-1)
  const loadingMore = useRef(false)
  const loadMore = async () => {
    if (url === null || last?.next_offset === undefined || loadingMore.current) return
    loadingMore.current = true
    setLoading(true)
    setError(null)
    try {
      const page =
        post === undefined
          ? await api<P>(`${url}&offset=${last.next_offset}`)
          : await api<P>(url, { method: 'POST', body: { q: post, offset: last.next_offset } })
      setMore((m) => [...m, page])
    } catch (e) {
      setError(errorText(e))
    } finally {
      loadingMore.current = false
      setLoading(false)
    }
  }
  return { first, pages, last, loading, error, loadMore, answered, settled }
}

function ResultPages({
  workspace,
  url,
  cardsUrl,
  recordsUrl,
  conversationsUrl,
  query,
  onOpen,
  onClose,
}: {
  workspace: number
  url: string
  cardsUrl: string
  recordsUrl: string
  conversationsUrl: string | null
  query: SearchQuery
  onOpen: (result: SearchResult) => void
  onClose: () => void
}) {
  const docs = usePages<SearchPage>(url, query.q)
  const cards = usePages<CardPage>(cardsUrl)
  const records = usePages<RecordPage>(recordsUrl)
  const conversations = usePages<ConversationPage>(conversationsUrl)
  const { first, pages, last, loading, error } = docs
  const results = pages.flatMap((p) => p.results)
  const cardResults = cards.pages.flatMap((p) => p.results)
  const recordResults = records.pages.flatMap((p) => p.results)
  const conversationResults = conversations.pages.flatMap((p) => p.results)
  const t = useT()
  const format = useFormat()
  const notice = last && noticeText(t, last)
  const othersAnswered = cards.answered && records.answered && conversations.answered
  const recordsMore = records.last?.next_offset !== undefined
  const nothingElse =
    cardResults.length === 0 && recordResults.length === 0 && conversationResults.length === 0 && !recordsMore

  return (
    <section className="search-results" aria-label={t('search.results.label')}>
      <div className="search-results-head">
        <Heading level={2} size="title" tabIndex={-1} data-results-title>
          {query.scope === 'workspace'
            ? t.rich('search.results.titleEverywhere', {
                q: query.q,
                muted: (text) => <span className="search-muted">{text}</span>,
              })
            : t('search.results.title', { q: query.q })}
        </Heading>
        <Button variant="ghost" icon="close" onClick={onClose}>
          {t('search.results.close')}
        </Button>
      </div>
      {notice && (
        <div role="status">
          <NoticeBox tone="neutral">{notice}</NoticeBox>
        </div>
      )}
      {(first.error || error) && <NoticeBox tone="danger">{first.error ?? error}</NoticeBox>}
      {!first.data && !first.error && <Searching label={t('search.results.searching')} />}
      {first.data && results.length === 0 && othersAnswered && nothingElse && (
        <EmptyState icon={<Icon name="search" size={24} />} title={t('search.results.none')} />
      )}
      {results.length > 0 && (
        <Panel>
          <Rows>
            {results.map((r) => (
              <Row
                key={`${r.space_id}/${r.path}`}
                leading={<Icon name={docIcon(r.path)} size={18} />}
                title={documentTitle(r)}
                onOpen={() => onOpen(r)}
                detail={
                  <>
                    <Details items={[query.scope === 'workspace' && r.space_name, r.path]} />
                    <Snippet pieces={r.snippet} path={r.path} />
                  </>
                }
              />
            ))}
          </Rows>
        </Panel>
      )}
      {last?.next_offset !== undefined && (
        <div className="search-more">
          <Button size="sm" onClick={docs.loadMore} loading={loading}>
            {t('search.results.more')}
          </Button>
        </div>
      )}
      {(first.data || first.error) && !cards.settled && <Searching label={t('search.cards.searching')} />}
      {cards.first.error && (
        <NoticeBox tone="danger">{t('search.cards.failed', { error: cards.first.error })}</NoticeBox>
      )}
      {cards.pages.some((p) => p.incomplete) && <NoticeBox tone="info">{t('search.cards.incomplete')}</NoticeBox>}
      {cardResults.length > 0 && (
        <>
          <Heading level={3}>{t('search.cards.title')}</Heading>
          <Panel>
            <Rows label={t('search.cards.label')}>
              {cardResults.map((c) => (
                <Row
                  key={c.card_id}
                  leading={<Icon name="boards" size={18} />}
                  title={c.title}
                  href={routePath({
                    workspace,
                    section: 'boards',
                    item: boardItem(c.space_id, c.board_id, c.card_id),
                  })}
                  detail={
                    <>
                      <Details items={[c.space_name, c.board_name, t(COLUMNS[c.column])]} />
                      <Snippet pieces={c.snippet} />
                    </>
                  }
                />
              ))}
            </Rows>
          </Panel>
          {cards.last?.next_offset !== undefined && (
            <div className="search-more">
              <Button size="sm" onClick={cards.loadMore} loading={cards.loading}>
                {t('search.cards.more')}
              </Button>
            </div>
          )}
          {cards.error && <NoticeBox tone="danger">{cards.error}</NoticeBox>}
        </>
      )}
      {(first.data || first.error) && !records.settled && <Searching label={t('search.records.searching')} />}
      {records.first.error && (
        <NoticeBox tone="danger">{t('search.records.failed', { error: records.first.error })}</NoticeBox>
      )}
      {records.pages.some((p) => p.incomplete) && <NoticeBox tone="info">{t('search.records.incomplete')}</NoticeBox>}
      {recordResults.length > 0 && (
        <>
          <Heading level={3}>{t('search.records.title')}</Heading>
          <Panel>
            <Rows label={t('search.records.label')}>
              {recordResults.map((r) => (
                <Row
                  key={`${r.app_id}/${r.record_id}`}
                  leading={<Icon name="apps" size={18} />}
                  title={r.app_name}
                  href={appPath(workspace, r.space_id, r.app_id)}
                  detail={
                    <>
                      <Details items={[r.space_name, r.app_name]} />
                      <Snippet pieces={r.snippet} />
                    </>
                  }
                />
              ))}
            </Rows>
          </Panel>
        </>
      )}
      {recordsMore && (
        <div className="search-more">
          <Button size="sm" onClick={records.loadMore} loading={records.loading}>
            {t('search.records.more')}
          </Button>
        </div>
      )}
      {records.error && <NoticeBox tone="danger">{records.error}</NoticeBox>}
      {(first.data || first.error) && !conversations.settled && (
        <Searching label={t('search.conversations.searching')} />
      )}
      {conversations.first.error && (
        <NoticeBox tone="danger">{t('search.conversations.failed', { error: conversations.first.error })}</NoticeBox>
      )}
      {conversations.pages.some((p) => p.incomplete) && (
        <NoticeBox tone="info">{t('search.conversations.incomplete')}</NoticeBox>
      )}
      {conversationResults.length > 0 && (
        <>
          <Heading level={3}>{t('search.conversations.title')}</Heading>
          <Panel>
            <Rows label={t('search.conversations.label')}>
              {conversationResults.map((c) => (
                <Row
                  key={c.conversation_id}
                  leading={<Icon name="conversations" size={18} />}
                  title={c.title || t('search.conversations.untitled')}
                  href={routePath({ workspace, section: 'conversations', item: String(c.conversation_id) })}
                  detail={
                    <>
                      <Details
                        items={[
                          c.archived && t('search.conversations.archived'),
                          t('search.conversations.updated', { when: format.dateTime(c.updated_at) }),
                        ]}
                      />
                      <Snippet pieces={c.snippet} />
                    </>
                  }
                />
              ))}
            </Rows>
          </Panel>
          {conversations.last?.next_offset !== undefined && (
            <div className="search-more">
              <Button size="sm" onClick={conversations.loadMore} loading={conversations.loading}>
                {t('search.conversations.more')}
              </Button>
            </div>
          )}
          {conversations.error && <NoticeBox tone="danger">{conversations.error}</NoticeBox>}
        </>
      )}
    </section>
  )
}

function Searching({ label }: { label: string }) {
  return (
    <div className="search-loading" role="status">
      <VisuallyHidden>{label}</VisuallyHidden>
      {['45%', '35%', '50%'].map((width, i) => (
        <span key={width} className="search-loading-row">
          <Skeleton width={width} />
          <Skeleton width={i === 1 ? '80%' : '90%'} />
        </span>
      ))}
    </div>
  )
}

export function Snippet({ pieces, path }: { pieces: SearchResult['snippet']; path?: string }) {
  const shown = cleanSnippet(pieces, { markdown: path !== undefined && isMarkdownPath(path) })
  if (shown.length === 0) return null
  return (
    <span className="search-snippet">
      {byPlace(shown).map(({ key, item: s }) =>
        s.match ? <mark key={key}>{s.text}</mark> : <span key={key}>{s.text}</span>,
      )}
    </span>
  )
}

const COLUMNS: Record<CardResult['column'], Key> = {
  backlog: 'boards.columns.backlog',
  todo: 'boards.columns.todo',
  doing: 'boards.columns.doing',
  review: 'boards.columns.review',
  done: 'boards.columns.done',
  archived: 'boards.columns.archived',
}
