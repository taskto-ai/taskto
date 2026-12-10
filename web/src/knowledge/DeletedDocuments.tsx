import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, api, errorText, forAccount, forLogin } from '../api'
import type { DeletedDocumentList, KnowledgeDeletedDocument } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { browserLogin } from '../offline/pendingSignOut'
import { sameLogin, sessionUser } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import { authorName, type Change, encodePath, useMounted } from './docs'
import './DeletedDocuments.css'

type State = 'idle' | 'restoring' | 'restored' | 'taken'

type Item = { id: number; doc: KnowledgeDeletedDocument; state: State; error: string | null }

const PAGE = 50

export function DeletedDocuments({
  base,
  canWrite,
  onChanged,
  onRestored,
  onOpen,
  onClose,
}: {
  base: string
  canWrite: boolean
  onChanged: () => void
  onRestored: (path: string) => void
  onOpen: (path: string) => void
  onClose: () => void
}) {
  const t = useT()
  const f = useFormat()
  const mounted = useMounted()
  const [items, setItems] = useState<Item[]>([])
  const [next, setNext] = useState<string | undefined>(undefined)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [retryFrom, setRetryFrom] = useState<string | undefined>(undefined)
  const [cursorError, setCursorError] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const request = useRef(0)
  const ids = useRef(0)
  const restored = useRef(new Set<string>())
  const opened = useRef<{ same: () => boolean; headers: Record<string, string> } | null>(null)
  if (opened.current === null) {
    const user = sessionUser()
    opened.current = {
      same: sameLogin(),
      headers: { ...(user === null ? {} : forAccount(user)), ...forLogin(browserLogin()?.session) },
    }
  }

  const load = useCallback(
    async (cursor?: string) => {
      const mine = ++request.current
      const login = opened.current as NonNullable<typeof opened.current>
      const ok = () => login.same() && mounted.current && request.current === mine
      setLoading(true)
      setError(null)
      setCursorError(false)
      try {
        const query = new URLSearchParams({ limit: String(PAGE) })
        if (cursor) query.set('cursor', cursor)
        const page = await api<DeletedDocumentList>(`${base}/deleted-documents?${query}`, { headers: login.headers })
        if (!ok()) return
        const fresh = (page.documents ?? []).map((doc): Item => {
          ids.current += 1
          return { id: ids.current, doc, state: restored.current.has(doc.path) ? 'taken' : 'idle', error: null }
        })
        setItems((current) => (cursor ? [...current, ...fresh] : fresh))
        setNext(page.next)
        setLoaded(true)
      } catch (err) {
        if (!ok()) return
        setError(errorText(err))
        const refused = cursor !== undefined && err instanceof ApiError && err.status === 400
        setCursorError(refused)
        setRetryFrom(refused ? undefined : cursor)
      } finally {
        if (ok()) setLoading(false)
      }
    },
    [base, mounted],
  )

  useEffect(() => {
    void load()
    return () => {
      request.current += 1
    }
  }, [load])

  const patch = (id: number, change: Partial<Item>) =>
    setItems((current) => current.map((item) => (item.id === id ? { ...item, ...change } : item)))

  const restore = async (item: Item) => {
    const login = opened.current as NonNullable<typeof opened.current>
    const ok = () => login.same() && mounted.current
    patch(item.id, { state: 'restoring', error: null })
    try {
      await api<Change>(`${base}/restore/${encodePath(item.doc.path)}`, {
        method: 'POST',
        body: { commit: item.doc.commit, if_absent: true },
        headers: login.headers,
      })
      if (!ok()) return
      restored.current.add(item.doc.path)
      setItems((current) =>
        current.map((other) => {
          if (other.id === item.id) return { ...other, state: 'restored' }
          return other.doc.path === item.doc.path && other.state === 'idle' ? { ...other, state: 'taken' } : other
        }),
      )
      onChanged()
      onRestored(item.doc.path)
    } catch (err) {
      if (!ok()) return
      if (err instanceof ApiError && err.code === 'doc_path_taken') {
        patch(item.id, { state: 'taken', error: null })
      } else {
        patch(item.id, { state: 'idle', error: errorText(err) })
      }
    }
  }

  const detail = (item: Item) =>
    t('knowledge.deletedList.deletedBy', {
      time: f.dateTime(item.doc.deleted_at),
      name: authorName(item.doc.author, t),
    })

  const status = (item: Item) => {
    if (item.state === 'restored') return <Badge tone="success">{t('knowledge.deletedList.restored')}</Badge>
    if (item.state === 'taken' || !item.doc.restorable) {
      return <Badge tone="neutral">{t('knowledge.deletedList.cannotRestore')}</Badge>
    }
    return null
  }

  const actions = (item: Item) => {
    if (item.state === 'restored') {
      return (
        <Button size="sm" onClick={() => onOpen(item.doc.path)}>
          {t('knowledge.deletedList.open')}
        </Button>
      )
    }
    if (!canWrite || item.state === 'taken' || !item.doc.restorable) return null
    return (
      <Button size="sm" loading={item.state === 'restoring'} onClick={() => void restore(item)}>
        {t('knowledge.deletedList.restore')}
      </Button>
    )
  }

  const explanation = (item: Item) => {
    if (item.state === 'taken') return t('knowledge.deletedList.taken', { path: item.doc.path })
    if (item.state !== 'restored' && !item.doc.restorable) return t('knowledge.deletedList.notRestorable')
    return null
  }

  const empty = loaded && items.length === 0 && next === undefined && !error

  return (
    <Dialog
      open
      size="lg"
      title={t('knowledge.deletedList.title')}
      description={t('knowledge.deletedList.description')}
      onClose={onClose}
      actions={<Button onClick={onClose}>{t('common.close')}</Button>}
    >
      <div className="kb-deleted-list">
        {!canWrite && loaded && items.length > 0 && (
          <Notice tone="neutral">{t('knowledge.deletedList.readOnly')}</Notice>
        )}
        {error && (
          <Notice
            tone="danger"
            action={
              <Button size="sm" onClick={() => void load(retryFrom)}>
                {t(cursorError ? 'knowledge.deletedList.startAgain' : 'app.tryAgain')}
              </Button>
            }
          >
            {error}
          </Notice>
        )}
        {items.length > 0 && (
          <Rows label={t('knowledge.deletedList.title')}>
            {items.map((item) => {
              const why = explanation(item)
              return (
                <Row
                  key={item.id}
                  title={item.doc.path}
                  detail={
                    <>
                      <span>{detail(item)}</span>
                      {why && <span className="kb-deleted-list-why">{why}</span>}
                      {item.error && (
                        <span className="kb-error" role="alert">
                          {item.error}
                        </span>
                      )}
                    </>
                  }
                  status={status(item)}
                  actions={actions(item)}
                  actionsBelow
                />
              )
            })}
          </Rows>
        )}
        {loading && !loaded && (
          <div role="status" aria-label={t('knowledge.deletedList.loading')}>
            <Skeleton />
          </div>
        )}
        {empty && (
          <EmptyState title={t('knowledge.deletedList.empty')}>{t('knowledge.deletedList.emptyHelp')}</EmptyState>
        )}
        {next !== undefined && !error && (
          <div className="kb-deleted-list-more">
            <Button loading={loading} onClick={() => void load(next)}>
              {t('knowledge.deletedList.older')}
            </Button>
          </div>
        )}
      </div>
    </Dialog>
  )
}
