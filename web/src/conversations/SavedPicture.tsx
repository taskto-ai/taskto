import { type ReactNode, type RefObject, useEffect, useRef, useState } from 'react'
import { useT } from '../i18n'
import { REDUCED_MOTION, useMediaQuery } from '../media'
import { documentItem, Link, routePath } from '../router'
import { onSessionChange, sameSession } from '../session'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { checkedPicture, readSavedPicture } from './pictureFile'
import type { SavedPicture as Picture } from './savedPictures'
import './SavedPictures.css'

const NEAR = '600px 0px'

function useNear(ref: RefObject<Element | null>): boolean {
  const [near, setNear] = useState(false)
  useEffect(() => {
    const el = ref.current
    if (near || !el) return
    if (typeof IntersectionObserver === 'undefined') {
      setNear(true)
      return
    }
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) setNear(true)
      },
      { root: el.closest('.ui-chat-transcript'), rootMargin: NEAR },
    )
    observer.observe(el)
    return () => observer.disconnect()
  }, [ref, near])
  return near
}

function useBytes({ name, saved, current }: Picture, wanted: boolean, onFailed: () => void): ArrayBuffer | null {
  const [bytes, setBytes] = useState<ArrayBuffer | null>(null)
  const failed = useRef(onFailed)
  failed.current = onFailed
  useEffect(() => {
    if (!wanted) return
    const controller = new AbortController()
    const same = sameSession()
    const unsubscribe = onSessionChange(() => {
      controller.abort()
      setBytes(null)
      failed.current()
    })
    const settle = (read: ArrayBuffer | null) => {
      if (controller.signal.aborted || !same()) return
      if (read) setBytes(read)
      else failed.current()
    }
    readSavedPicture({ name, saved, current }, controller.signal).then(settle, () => settle(null))
    return () => {
      unsubscribe()
      controller.abort()
    }
  }, [name, saved, current, wanted])
  return bytes
}

function useAddress(name: string, bytes: ArrayBuffer | null, onFailed: () => void): string | null {
  const [address, setAddress] = useState<string | null>(null)
  const still = useMediaQuery(REDUCED_MOTION)
  const failed = useRef(onFailed)
  failed.current = onFailed
  useEffect(() => {
    if (!bytes) return
    let open = true
    let url: string | null = null
    const show = (picture: string | Blob | null) => {
      if (!open) return
      if (!picture) return failed.current()
      if (typeof picture !== 'string') url = URL.createObjectURL(picture)
      setAddress(url ?? (picture as string))
    }
    checkedPicture(name, bytes, still).then(show, () => show(null))
    return () => {
      open = false
      if (url) URL.revokeObjectURL(url)
    }
  }, [name, bytes, still])
  return bytes && address
}

export function SavedPicture({
  picture,
  workspace,
  label,
  onFailed,
  children,
}: {
  picture: Picture
  workspace: number
  label?: string
  onFailed: () => void
  children?: ReactNode
}) {
  const t = useT()
  const box = useRef<HTMLSpanElement>(null)
  const [drawn, setDrawn] = useState(false)
  const bytes = useBytes(picture, useNear(box), onFailed)
  const address = useAddress(picture.name, bytes, onFailed)
  const shown = drawn && address !== null
  return (
    <span className="ui-chat-picture" aria-busy={!shown}>
      <span className="ui-chat-picture-box" ref={box}>
        {!shown && (
          <>
            <Skeleton shape="block" height="100%" />
            <VisuallyHidden>{t('conversations.pictures.loading')}</VisuallyHidden>
          </>
        )}
        {address && (
          <img
            className="ui-chat-picture-image"
            alt={label || t('conversations.pictures.picture', { name: picture.name })}
            hidden={!shown}
            onLoad={() => setDrawn(true)}
            onError={onFailed}
            src={address}
          />
        )}
      </span>
      <span className="ui-chat-picture-caption">
        {shown && (
          <Link
            className="ui-chat-picture-link"
            href={routePath({ workspace, section: 'knowledge', item: documentItem(picture.space, picture.path) })}
            aria-label={t('conversations.pictures.open', { name: picture.name })}
          >
            {picture.name}
          </Link>
        )}
        {shown && children}
      </span>
    </span>
  )
}
