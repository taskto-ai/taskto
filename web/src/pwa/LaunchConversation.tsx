import { useEffect, useRef, useState } from 'react'
import { ApiError, api, apiBytesResponse, DisplayError, forAccount, forLogin, type Me, type Space, ws } from '../api'
import { Thumb } from '../conversations/Attach'
import { documentUrl, type FileRef, folderFor, MAX_ATTACHMENTS } from '../conversations/attachmentFiles'
import { FirstMessage } from '../conversations/FirstMessage'
import { useT } from '../i18n'
import { loginIsCurrent } from '../offline/pendingSignOut'
import { onSessionChange, SessionEnded, sameLogin, sessionUser } from '../session'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'
import { PaperPlane } from '../ui/PaperPlane'
import { isStandalone } from './install'
import '../conversations/Conversations.css'

type Incoming = { file: File; extension: string; link?: string }
type Item = Incoming & { path: string; saved?: FileRef }

async function receive(user: number, session: string): Promise<Item[] | null> {
  const worker = navigator.serviceWorker?.controller
  if (!worker || !session || !isStandalone()) return null
  const { port1, port2 } = new MessageChannel()
  try {
    const files = await new Promise<Incoming[] | null>((resolve) => {
      const timer = setTimeout(() => resolve(null), 5000)
      port1.onmessage = ({ data }) => {
        clearTimeout(timer)
        resolve(data)
      }
      worker.postMessage({ type: 'TAKE_SHARE', user, session }, [port2])
    })
    if (!files?.length || files.length > MAX_ATTACHMENTS) return null
    return files.map((item) => ({
      ...item,
      path: `${folderFor(new Date())}/shared-${crypto.randomUUID()}.${item.extension}`,
    }))
  } catch {
    return null
  } finally {
    port1.close()
  }
}

async function sameBytes(left: Blob, right: Blob): Promise<boolean> {
  if (left.size !== right.size) return false
  const [a, b] = await Promise.all([left.arrayBuffer(), right.arrayBuffer()])
  const first = new Uint8Array(a)
  const second = new Uint8Array(b)
  return first.every((byte, index) => byte === second[index])
}

async function storedVersion(url: string, file: Blob, headers: Record<string, string>): Promise<string | null> {
  const entry = await api<{ version?: string; size?: number }>(`${url}?metadata=true`, { headers })
  if (!entry.version || entry.size !== file.size) return null
  const response = await apiBytesResponse(`${url}?raw=true`, { headers })
  return (await sameBytes(file, await response.blob())) ? entry.version : null
}

export function LaunchConversation({ workspace, me, share }: { workspace: number; me: Me; share: boolean }) {
  const t = useT()
  const user = me.user.id
  const session = me.session ?? ''
  const [unreceived] = useState(() => share && new URLSearchParams(window.location.search).get('unreceived') === '1')
  const [items, setItems] = useState<Item[] | null | undefined>(unreceived ? null : undefined)
  const request = useRef<ReturnType<typeof receive> | null>(null)
  const [current] = useState(() => sameLogin())
  const active = useRef(false)
  useEffect(() => {
    if (!share || unreceived) return
    active.current = true
    request.current ??= receive(user, session)
    const discard = () => {
      active.current = false
      setItems(null)
    }
    const check = () => {
      if (!current() || !loginIsCurrent(user, session)) discard()
    }
    const off = onSessionChange(discard)
    window.addEventListener('storage', check)
    window.addEventListener('pagehide', discard)
    void request.current.then((files) => {
      request.current = null
      check()
      if (active.current) setItems(files)
    })
    return () => {
      active.current = false
      off()
      window.removeEventListener('storage', check)
      window.removeEventListener('pagehide', discard)
    }
  }, [share, unreceived, user, session, current])

  const headers = { ...forAccount(user), ...forLogin(session) }
  const check = () => {
    if (!active.current || !current() || user !== sessionUser() || !loginIsCurrent(user, session))
      throw new SessionEnded()
  }
  const upload = async () => {
    check()
    if (!items?.length) return []
    const { spaces } = await api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`, { headers })
    const space = spaces.find((s) => s.kind === 'private' && s.access === 'write' && !s.archived_at)
    if (!space) throw new DisplayError(t('conversations.attach.unavailable'))
    const refs: FileRef[] = []
    for (const item of items) {
      check()
      if (!item.saved) {
        const url = documentUrl(`${ws(workspace)}/spaces/${space.id}`, item.path)
        const version = await api<{ doc: { version: string } }>(url, { method: 'PUT', headers, bytes: item.file }).then(
          ({ doc }) => doc.version,
          async (error: unknown) => {
            if (!(error instanceof ApiError && error.status === 409 && error.code === 'doc_exists')) throw error
            const kept = await storedVersion(url, item.file, headers)
            if (kept === null) throw error
            return kept
          },
        )
        item.saved = { space: space.id, path: item.path, version }
      }
      refs.push(item.saved)
    }
    check()
    return refs
  }
  const chips = (busy: boolean) => (
    <ul className="ui-chat-attach-list" aria-label={t('conversations.attach.listLabel')}>
      {items?.map((item) => {
        const name = item.link ?? item.file.name
        return (
          <li key={item.path} className="ui-chat-attach-item">
            {item.file.type.startsWith('image/') && <Thumb className="ui-chat-attach-thumb" file={item.file} />}
            <span className={item.link ? 'ui-chat-share-link' : 'ui-chat-attach-name'} dir="auto" title={name}>
              {name}
            </span>
            <IconButton
              size="sm"
              icon="close"
              disabled={busy}
              label={t('conversations.attach.remove', { name })}
              onClick={() => setItems(items.filter((other) => other !== item))}
            />
          </li>
        )
      })}
    </ul>
  )
  return (
    <section className="ui-chat ui-chat-none">
      {share && !items ? (
        items === undefined ? (
          <PaperPlane />
        ) : (
          <Notice tone="warning">{t(unreceived ? 'pwa.share.unreceived' : 'pwa.share.failed')}</Notice>
        )
      ) : (
        <FirstMessage
          workspace={workspace}
          base={`${ws(workspace)}/conversations/launch`}
          className="ui-chat-first"
          heading={t('palette.actions.newConversation')}
          intro={items?.length ? <p className="ui-chat-first-intro">{t('pwa.share.review')}</p> : null}
          local={
            share
              ? { count: items?.length ?? 0, headers, upload, check, chips: items?.length ? chips : undefined }
              : undefined
          }
          autoFocus={!share}
        />
      )}
    </section>
  )
}
