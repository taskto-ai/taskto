import { useEffect, useState } from 'react'
import { ApiError, api, apiBytesResponse, type Conversation, errorText, ws } from '../api'
import type { FileItem, FileList } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useMounted } from '../mounted'
import { Link, routePath, useNavigate } from '../router'
import { sessionUser, steps } from '../session'
import { useSpaces } from '../spaces'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Icon } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { MyFiles } from './MyFiles'
import { useFileSources } from './sources'
import './Files.css'

type FolderPart = { id: string; name: string }

const folderStorageKey = (workspace: number, source: number, id: string) =>
  `taskto:files:folders:${sessionUser()}:${workspace}:${source}:${id}`

function sourcePath(workspace: number, id: number, folders: FolderPart[] = []) {
  const json = JSON.stringify(folders)
  const encoded = folders.length
    ? btoa(Array.from(new TextEncoder().encode(json), (byte) => String.fromCharCode(byte)).join(''))
        .replaceAll('+', '-')
        .replaceAll('/', '_')
        .replaceAll('=', '')
    : ''
  const path = routePath({ workspace, section: 'files', item: `source:${id}${encoded ? `:${encoded}` : ''}` })
  if (new TextEncoder().encode(path).length <= 512) return path
  try {
    const key = Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
      byte.toString(16).padStart(2, '0'),
    ).join('')
    sessionStorage.setItem(folderStorageKey(workspace, id, key), json)
    return routePath({ workspace, section: 'files', item: `source:${id}:saved-${key}` })
  } catch {
    return undefined
  }
}

function sourceRoute(workspace: number, item?: string): { id: number; folders: FolderPart[] } | null {
  const match = /^source:(\d+)(?::([A-Za-z0-9_-]+))?$/.exec(item ?? '')
  if (!match) return null
  try {
    const id = Number(match[1])
    const value = match[2]
    const json = value?.startsWith('saved-')
      ? sessionStorage.getItem(folderStorageKey(workspace, id, value.slice(6)))
      : value
        ? new TextDecoder('utf-8', { fatal: true }).decode(
            Uint8Array.from(atob(value.replaceAll('-', '+').replaceAll('_', '/')), (char) => char.charCodeAt(0)),
          )
        : '[]'
    if (json === null) return null
    const folders: unknown = JSON.parse(json)
    if (
      !Array.isArray(folders) ||
      !folders.every((part) => part && typeof part.id === 'string' && typeof part.name === 'string')
    )
      return null
    return { id, folders }
  } catch {
    return null
  }
}

export function FilesPage({ workspace, item }: { workspace: number; item?: string }) {
  const t = useT()
  const { sources, error } = useFileSources(workspace)
  const { spaces } = useSpaces(workspace)
  const selected = sourceRoute(workspace, item)
  const source = selected && sources?.find((s) => s.id === selected.id)
  const mine = item === 'mine' || item?.startsWith('folder:')
  return (
    <Page>
      <PageHeader
        title={
          mine
            ? t('files.mine.title')
            : selected
              ? (source?.display_name ?? t('files.sourceUnavailable'))
              : t('files.library')
        }
        help={!item ? t('files.description') : undefined}
        path={item ? <Link href={routePath({ workspace, section: 'files' })}>{t('files.library')}</Link> : undefined}
      />
      {error && <Notice tone="warning">{t('files.sourcesError')}</Notice>}
      {mine ? (
        <MyFiles
          key={workspace}
          workspace={workspace}
          initialFolder={item?.startsWith('folder:') ? item.slice(7) : ''}
        />
      ) : selected ? (
        source ? (
          <Browser
            key={`${workspace}:${source.id}:${JSON.stringify(selected.folders)}`}
            workspace={workspace}
            integration={source.id}
            microsoft={source.provider === 'microsoft_files'}
            routeFolders={selected.folders}
          />
        ) : (
          sources && <EmptyState title={t('files.sourceUnavailable')} />
        )
      ) : (
        <div className="library-groups">
          <section>
            <h2>{t('files.personal')}</h2>
            <Rows>
              <Row
                title={t('files.mine.title')}
                leading={<Icon name="folder" />}
                href={routePath({ workspace, section: 'files', item: 'mine' })}
              />
            </Rows>
          </section>
          <section>
            <h2>{t('files.teamSpaces')}</h2>
            {spaces.data?.some((s) => s.kind === 'shared' && !s.archived_at && s.access !== 'none') ? (
              <Rows>
                {spaces.data
                  .filter((s) => s.kind === 'shared' && !s.archived_at && s.access !== 'none')
                  .map((s) => (
                    <Row
                      key={s.id}
                      title={s.name}
                      leading={<Icon name="knowledge" />}
                      href={routePath({ workspace, section: 'knowledge', item: String(s.id) })}
                    />
                  ))}
              </Rows>
            ) : (
              spaces.data && <p>{t('files.noTeamSpaces')}</p>
            )}
            {spaces.error && <Notice tone="danger">{spaces.error}</Notice>}
          </section>
          <section>
            <h2>{t('files.connectedSources')}</h2>
            {sources?.length ? (
              <Rows>
                {sources.map((s) => (
                  <Row
                    key={s.id}
                    title={s.display_name}
                    leading={<Icon name="folder" />}
                    href={sourcePath(workspace, s.id)}
                  />
                ))}
              </Rows>
            ) : (
              sources && <p>{t('files.noSources')}</p>
            )}
          </section>
        </div>
      )}
    </Page>
  )
}

function Browser({
  workspace,
  integration,
  microsoft,
  routeFolders,
}: {
  workspace: number
  integration: number
  microsoft: boolean
  routeFolders: FolderPart[]
}) {
  const t = useT()
  const f = useFormat()
  const base = `${ws(workspace)}/files/${integration}/items`
  const navigate = useNavigate()
  const [localFolders, setLocalFolders] = useState<FolderPart[] | null>(null)
  const currentFolders = localFolders ?? routeFolders
  const folders = [
    { id: microsoft ? '' : 'root', name: t(microsoft ? 'files.microsoft.root' : 'files.root') },
    ...currentFolders,
  ]
  const setFolders = (next: FolderPart[]) => {
    const parts = next.slice(1)
    const path = sourcePath(workspace, integration, parts)
    setLocalFolders(path ? null : parts)
    if (path) navigate(path)
  }
  const [input, setInput] = useState('')
  const [query, setQuery] = useState('')
  const [page, setPage] = useState<{ token: string } | null>(null)
  const [loadingPage, setLoadingPage] = useState(false)
  const [list, setList] = useState<FileList | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [selected, setSelected] = useState<FileItem | null>(null)
  const folder = folders[folders.length - 1].id
  const scope = microsoft ? currentFolders.find((part) => part.id.startsWith('drive:'))?.id : undefined
  useEffect(() => {
    const controller = new AbortController()
    setError(null)
    const params = new URLSearchParams(query ? { q: query, ...(scope ? { scope } : {}) } : { folder })
    if (page) params.set('page', page.token)
    setLoadingPage(page !== null)
    void api<FileList>(`${base}${query ? '/search' : ''}?${params}`, { signal: controller.signal })
      .then((data) => {
        if (!controller.signal.aborted)
          setList((old) => (page && old ? { ...data, items: [...old.items, ...data.items] } : data))
      })
      .catch((e: unknown) => {
        if (!controller.signal.aborted) setError(e)
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoadingPage(false)
      })
    return () => controller.abort()
  }, [base, folder, query, page, scope])
  const reset = () => {
    setPage(null)
    setList(null)
    setSelected(null)
  }
  if (
    error instanceof ApiError &&
    (error.code === 'files_not_connected' || error.code === 'integration_connection_expired')
  )
    return (
      <EmptyState
        title={t(microsoft ? 'files.microsoft.notConnected' : 'files.notConnected')}
        actions={
          <Link href={routePath({ workspace, section: 'settings', item: 'connections' })}>
            {t(microsoft ? 'files.microsoft.connect' : 'files.connect')}
          </Link>
        }
      >
        {t(microsoft ? 'files.microsoft.connectHelp' : 'files.connectHelp')}
      </EmptyState>
    )
  return (
    <div className="files-browser">
      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (query !== input.trim()) {
            reset()
            setQuery(input.trim())
          }
        }}
        className="files-search"
      >
        <label htmlFor="files-search">
          {t('files.search')}{' '}
          <Input id="files-search" value={input} maxLength={200} onChange={(e) => setInput(e.target.value)} />
        </label>
        <Button type="submit" icon="search">
          {t('files.search')}
        </Button>
      </form>
      <nav aria-label={t('files.breadcrumbs')} className="files-breadcrumbs">
        {folders.map((part, i) => (
          <Button
            key={part.id}
            variant="ghost"
            onClick={() => {
              if (!query && i === folders.length - 1) return
              reset()
              setQuery('')
              setInput('')
              setFolders(folders.slice(0, i + 1))
            }}
          >
            {part.name}
          </Button>
        ))}
      </nav>
      {error !== null && <Notice tone="danger">{errorText(error)}</Notice>}
      {list && list.items.length === 0 && <EmptyState title={t('files.empty')} />}
      {list && list.items.length > 0 && (
        <Rows>
          {list.items.map((item) => (
            <Row
              key={item.id}
              title={
                microsoft && item.id === 'my-files'
                  ? t('files.microsoft.myFiles')
                  : microsoft && item.id === 'sites'
                    ? t('files.microsoft.sites')
                    : item.name
              }
              leading={<Icon name={item.kind === 'folder' ? 'folder' : 'file'} />}
              detail={[
                item.modifiedAt ? t('files.modified', { date: f.dateTime(item.modifiedAt) }) : '',
                item.size !== null ? f.bytes(item.size) : '',
              ]
                .filter(Boolean)
                .join(' · ')}
              onOpen={() => {
                if (item.kind === 'folder') {
                  reset()
                  setQuery('')
                  setInput('')
                  setFolders([...folders, { id: item.id, name: item.name }])
                } else setSelected(item)
              }}
            />
          ))}
        </Rows>
      )}
      {list?.next && (
        <Button onClick={() => setPage({ token: list.next })} loading={loadingPage}>
          {t('files.more')}
        </Button>
      )}
      {selected && (
        <Preview key={selected.id} workspace={workspace} base={base} item={selected} close={() => setSelected(null)} />
      )}
    </div>
  )
}

function Preview({
  workspace,
  base,
  item,
  close,
}: {
  workspace: number
  base: string
  item: FileItem
  close: () => void
}) {
  const t = useT()
  const [sending, setSending] = useState(false)
  const [content, setContent] = useState<{ text?: string; url?: string; type: string } | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    const controller = new AbortController()
    let url: string | undefined
    void apiBytesResponse(`${base}/${encodeURIComponent(item.id)}/content`, { signal: controller.signal })
      .then(async (response) => {
        const type = (response.headers.get('content-type') ?? '').split(';')[0].toLowerCase()
        if (type === 'application/pdf' || ['image/png', 'image/jpeg', 'image/gif', 'image/webp'].includes(type)) {
          const blob = await response.blob()
          if (!controller.signal.aborted) {
            url = URL.createObjectURL(blob)
            setContent({ url, type })
          }
        } else if (type === 'text/plain' || type === 'text/csv') {
          const text = await response.text()
          if (!controller.signal.aborted) setContent({ text, type })
        } else if (!controller.signal.aborted) setContent({ type })
      })
      .catch((e: unknown) => {
        if (!controller.signal.aborted) setError(e)
      })
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [base, item.id])
  return (
    <section className="files-preview" aria-label={t('files.preview')}>
      <div className="files-preview-heading">
        <h2>{item.name}</h2>
        <Button variant="ghost" onClick={close} disabled={sending}>
          {t('files.close')}
        </Button>
      </div>
      {error !== null && <Notice tone="danger">{errorText(error)}</Notice>}
      {content?.text !== undefined && <pre>{content.text}</pre>}
      {content?.url &&
        (content.type === 'application/pdf' ? (
          <iframe title={item.name} sandbox="" src={content.url} />
        ) : (
          <img src={content.url} alt={item.name} />
        ))}
      {content && !content.url && content.text === undefined && <p>{t('files.unsupported')}</p>}
      <SendFile workspace={workspace} base={base} item={item} busy={sending} setBusy={setSending} />
    </section>
  )
}

function SendFile({
  workspace,
  base,
  item,
  busy,
  setBusy,
}: {
  workspace: number
  base: string
  item: FileItem
  busy: boolean
  setBusy: (busy: boolean) => void
}) {
  const t = useT()
  const [conversations, setConversations] = useState<Conversation[]>([])
  const [target, setTarget] = useState('new')
  const [request, setRequest] = useState(() => crypto.randomUUID())
  const [created, setCreated] = useState<number | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [sent, setSent] = useState(false)
  const mounted = useMounted()
  useEffect(() => {
    const controller = new AbortController()
    void api<{ conversations: Conversation[] }>(`${ws(workspace)}/conversations`, { signal: controller.signal })
      .then((result) => {
        if (!controller.signal.aborted) setConversations(result.conversations.filter((c) => c.role === 'owner'))
      })
      .catch((e: unknown) => {
        if (!controller.signal.aborted) setError(e)
      })
    return () => controller.abort()
  }, [workspace])
  const send = async () => {
    setBusy(true)
    setError(null)
    const step = steps(mounted)
    try {
      let id = target === 'new' ? created : Number(target)
      if (!id) {
        const conversation = await api<Conversation>(`${ws(workspace)}/conversations`, { method: 'POST', body: {} })
        if (!step.ok()) return
        id = conversation.id
        setCreated(id)
      }
      await api(`${base}/${encodeURIComponent(item.id)}/send`, {
        method: 'POST',
        body: { conversation_id: id, request_id: request },
      })
      if (step.ok()) setSent(true)
    } catch (e) {
      if (step.ok()) setError(e)
    } finally {
      if (step.ok()) setBusy(false)
    }
  }
  return (
    <div className="files-send">
      <label htmlFor="files-conversation">
        {t('files.conversation')}{' '}
        <Select
          id="files-conversation"
          value={target}
          disabled={busy}
          onChange={(e) => {
            setTarget(e.target.value)
            setRequest(crypto.randomUUID())
            setCreated(null)
            setError(null)
            setSent(false)
          }}
        >
          <option value="new">{t('files.newConversation')}</option>
          {conversations.map((c) => (
            <option key={c.id} value={c.id}>
              {c.title || t('files.untitled')}
            </option>
          ))}
        </Select>
      </label>
      <p>{t('files.sharedNotice')}</p>
      {error !== null && <Notice tone="danger">{errorText(error)}</Notice>}
      {sent ? (
        <Notice tone="success">{t('files.sent')}</Notice>
      ) : (
        <Button onClick={send} loading={busy}>
          {t('files.send')}
        </Button>
      )}
    </div>
  )
}
