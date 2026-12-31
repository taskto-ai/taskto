import { createContext, useContext, useState } from 'react'
import { api, type LinkPreview, linkPreviewImagePath, linkPreviewPath } from '../api'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Icon } from '../ui/Icon'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import './RemotePreview.css'

export type RemoteMedia = { workspace: number }

export const RemoteMediaContext = createContext<RemoteMedia | null>(null)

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

export function RemoteImage({ url, alt }: { url: string; alt: string }) {
  const media = useContext(RemoteMediaContext)
  if (!media) return null
  return <AskedImage key={`${media.workspace} ${url}`} workspace={media.workspace} url={url} alt={alt} />
}

const MAX_ADDRESS = 300

export function beyondHost(url: string): string {
  const u = new URL(url)
  const rest = u.pathname + u.search + u.hash
  return rest === '/' ? '' : rest
}

function AddressBeyond({ url }: { url: string }) {
  const t = useT()
  const rest = beyondHost(url)
  if (rest === '') return null
  const hidden = rest.length - MAX_ADDRESS
  return (
    <span className="ui-remote-address">
      {t('conversations.preview.addressBeyond')} <code dir="ltr">{rest.slice(0, MAX_ADDRESS)}</code>
      {hidden > 0 && ` ${t('conversations.preview.addressMore', { count: hidden })}`}
    </span>
  )
}

function AskedImage({ workspace, url, alt }: { workspace: number; url: string; alt: string }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  if (open) return <Picture workspace={workspace} url={url} alt={alt} />
  return (
    <span className="ui-remote-ask">
      <Button size="sm" icon="image" onClick={() => setOpen(true)} title={url}>
        {t('conversations.preview.loadImage', { host: webHost(url) })}
      </Button>
      {alt.trim() !== '' && <span className="ui-remote-alt">{alt}</span>}
      <AddressBeyond url={url} />
    </span>
  )
}

function Picture({ workspace, url, alt }: { workspace: number; url: string; alt: string }) {
  const t = useT()
  const [failed, setFailed] = useState(false)
  const host = webHost(url)
  if (failed) {
    return (
      <span className="ui-remote-note" role="status">
        <Icon name="image" size={16} />
        <span>{t('conversations.preview.failed')}</span>{' '}
        <a href={url} target="_blank" rel="noopener noreferrer">
          {alt || host}
        </a>
      </span>
    )
  }
  return (
    <img
      className="ui-remote-image"
      src={linkPreviewImagePath(workspace, url)}
      alt={alt || t('conversations.preview.imageFrom', { host })}
      loading="lazy"
      referrerPolicy="no-referrer"
      onError={() => setFailed(true)}
    />
  )
}

type CardState = { phase: 'loading' } | { phase: 'ready'; card: LinkPreview } | { phase: 'failed' }

export function LinkCard({ url }: { url: string }) {
  const media = useContext(RemoteMediaContext)
  if (!media) return null
  return <AskedCard key={`${media.workspace} ${url}`} workspace={media.workspace} url={url} />
}

function isPicture(card: LinkPreview): boolean {
  return card.image !== '' && card.title === '' && card.description === ''
}

function AskedCard({ workspace, url }: { workspace: number; url: string }) {
  const t = useT()
  const [state, setState] = useState<CardState | null>(null)
  const load = () => {
    setState({ phase: 'loading' })
    api<LinkPreview>(linkPreviewPath(workspace, url)).then(
      (card) => setState({ phase: 'ready', card }),
      () => setState({ phase: 'failed' }),
    )
  }
  const said =
    state?.phase === 'loading'
      ? t('conversations.preview.loading')
      : state?.phase === 'failed'
        ? t('conversations.preview.failed')
        : state?.phase === 'ready'
          ? state.card.title ||
            (isPicture(state.card) ? t('conversations.preview.imageFrom', { host: state.card.host }) : '')
          : ''
  return (
    <>
      <VisuallyHidden status>{said}</VisuallyHidden>
      {!state && (
        <span className="ui-remote-ask">
          <Button size="sm" icon="arrow" onClick={load} title={url}>
            {t('conversations.preview.loadCard', { host: webHost(url) })}
          </Button>
        </span>
      )}
      {state && state.phase !== 'ready' && (
        <span className="ui-remote-note" aria-hidden="true">
          {said}
        </span>
      )}
      {state?.phase === 'ready' &&
        (isPicture(state.card) ? (
          <Picture workspace={workspace} url={state.card.image} alt="" />
        ) : (
          <Card card={state.card} workspace={workspace} />
        ))}
    </>
  )
}

function Card({ card, workspace }: { card: LinkPreview; workspace: number }) {
  return (
    <a className="ui-remote-card" href={card.url} target="_blank" rel="noopener noreferrer">
      {card.image !== '' && (
        <img
          className="ui-remote-card-image"
          src={linkPreviewImagePath(workspace, card.image)}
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
