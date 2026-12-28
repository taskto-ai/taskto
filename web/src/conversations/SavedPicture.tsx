import { type ReactNode, type RefObject, useEffect, useRef, useState } from 'react'
import { useT } from '../i18n'
import { REDUCED_MOTION, useMediaQuery } from '../media'
import { documentItem, Link, routePath } from '../router'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { isHeld, useSharedPicture } from './sharedPictures'
import type { TurnPicture } from './turnPictures'
import './SavedPictures.css'

const NEAR = '600px 0px'

function useNear(ref: RefObject<Element | null>, picture: TurnPicture): boolean {
  const [near, setNear] = useState(() => isHeld(picture))
  useEffect(() => {
    const el = ref.current
    if (!el) return
    if (typeof IntersectionObserver === 'undefined') {
      setNear(true)
      return
    }
    const observer = new IntersectionObserver(
      (entries) => {
        const last = entries.at(-1)
        if (last) setNear(last.isIntersecting)
      },
      { root: el.closest('.ui-chat-transcript'), rootMargin: NEAR },
    )
    observer.observe(el)
    return () => observer.disconnect()
  }, [ref])
  return near
}

export function SavedPicture({
  picture,
  workspace,
  label,
  onFailed,
  children,
}: {
  picture: TurnPicture
  workspace: number
  label?: string
  onFailed: () => void
  children?: ReactNode
}) {
  const t = useT()
  const box = useRef<HTMLSpanElement>(null)
  const failed = useRef(onFailed)
  failed.current = onFailed
  const [drawn, setDrawn] = useState(false)
  const [named, setNamed] = useState(false)
  const shared = useSharedPicture(picture, useNear(box, picture), useMediaQuery(REDUCED_MOTION))
  const address = typeof shared === 'object' ? shared.src : null
  if (drawn && !address) setDrawn(false)
  const shown = drawn && address !== null
  useEffect(() => {
    if (shared === 'failed') failed.current()
  }, [shared])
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
            onLoad={() => {
              setDrawn(true)
              setNamed(true)
            }}
            onError={onFailed}
            src={address}
          />
        )}
      </span>
      <span className="ui-chat-picture-caption">
        {named && (
          <Link
            className="ui-chat-picture-link"
            href={routePath({ workspace, section: 'knowledge', item: documentItem(picture.space, picture.path) })}
            aria-label={t('conversations.pictures.open', { name: picture.name })}
          >
            {picture.name}
          </Link>
        )}
        {named && children}
      </span>
    </span>
  )
}
