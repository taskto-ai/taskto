import { createContext, useContext, useState } from 'react'
import { ApiError, api, type LinkPreview, linkPreviewImagePath, linkPreviewPath } from '../api'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Icon } from '../ui/Icon'
import './RemotePreview.css'

export type RemoteMedia = { workspace: number }

export const RemoteMediaContext = createContext<RemoteMedia | null>(null)

const opened = new Set<string>()

export function webHost(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./i, '')
  } catch {
    return url
  }
}

export function isWebUrl(raw: string): boolean {
  try {
    const u = new URL(raw)
    return (u.protocol === 'https:' || u.protocol === 'http:') && u.username === '' && u.password === ''
  } catch {
    return false
  }
}

function useOpened(url: string): [boolean, () => void] {
  const [open, setOpen] = useState(() => opened.has(url))
  return [
    open,
    () => {
      opened.add(url)
      setOpen(true)
    },
  ]
}

export function RemoteImage({ url, alt }: { url: string; alt: string }) {
  const t = useT()
  const media = useContext(RemoteMediaContext)
  const [open, show] = useOpened(url)
  const [failed, setFailed] = useState(false)
  if (!media) return null
  const host = webHost(url)
  if (failed) {
    return (
      <span className="ui-remote-note">
        <Icon name="image" size={16} />
        <span>{t('conversations.preview.failed')}</span>{' '}
        <a href={url} target="_blank" rel="noopener noreferrer">
          {alt || host}
        </a>
      </span>
    )
  }
  if (!open) {
    return (
      <span className="ui-remote-ask">
        <Button size="sm" icon="image" onClick={show} title={url}>
          {t('conversations.preview.loadImage', { host })}
        </Button>
        {alt.trim() !== '' && <span className="ui-remote-alt">{alt}</span>}
      </span>
    )
  }
  return (
    <img
      className="ui-remote-image"
      src={linkPreviewImagePath(media.workspace, url)}
      alt={alt || t('conversations.preview.imageFrom', { host })}
      loading="lazy"
      referrerPolicy="no-referrer"
      onError={() => setFailed(true)}
    />
  )
}

type CardState = { phase: 'loading' } | { phase: 'ready'; card: LinkPreview } | { phase: 'failed'; code?: string }

export function LinkCard({ url }: { url: string }) {
  const t = useT()
  const media = useContext(RemoteMediaContext)
  const [open, show] = useOpened(url)
  const [state, setState] = useState<CardState | null>(null)
  const [started, setStarted] = useState(false)
  if (!media) return null
  const host = webHost(url)
  const load = () => {
    show()
    setStarted(true)
    setState({ phase: 'loading' })
    api<LinkPreview>(linkPreviewPath(media.workspace, url)).then(
      (card) => setState({ phase: 'ready', card }),
      (e: unknown) => setState({ phase: 'failed', code: e instanceof ApiError ? e.code : undefined }),
    )
  }
  if (open && !started) queueMicrotask(load)
  if (!open) {
    return (
      <span className="ui-remote-ask">
        <Button size="sm" icon="arrow" onClick={load} title={url}>
          {t('conversations.preview.loadCard', { host })}
        </Button>
      </span>
    )
  }
  if (!state || state.phase === 'loading') {
    return <span className="ui-remote-note">{t('conversations.preview.loading')}</span>
  }
  if (state.phase === 'failed') {
    return <span className="ui-remote-note">{t('conversations.preview.failed')}</span>
  }
  const { card } = state
  return (
    <a className="ui-remote-card" href={card.url} target="_blank" rel="noopener noreferrer">
      {card.image !== '' && (
        <img
          className="ui-remote-card-image"
          src={linkPreviewImagePath(media.workspace, card.image)}
          alt=""
          loading="lazy"
          referrerPolicy="no-referrer"
          onError={(e) => {
            e.currentTarget.hidden = true
          }}
        />
      )}
      <span className="ui-remote-card-text">
        <span className="ui-remote-card-site">{card.site || card.host}</span>
        {card.title !== '' && <span className="ui-remote-card-title">{card.title}</span>}
        {card.description !== '' && <span className="ui-remote-card-description">{card.description}</span>}
      </span>
    </a>
  )
}
