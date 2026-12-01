import { type PointerEvent as ReactPointerEvent, useEffect, useRef, useState } from 'react'
import { errorText } from '../api'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { useT } from '../i18n'
import { encodePath } from '../knowledge/docs'
import { useLoadingStatus } from '../knowledge/loading'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { CursorLayer, type View } from './CursorLayer'
import { PresenceBar } from './PresenceBar'
import { ShapeView } from './shape'
import { useBoard } from './useBoard'
import { usePresence } from './usePresence'
import './Whiteboard.css'

const MIN_SCALE = 0.2
const MAX_SCALE = 5
const ZOOM_STEP = 1.1

const clamp = (scale: number) => Math.min(MAX_SCALE, Math.max(MIN_SCALE, scale))

export function Whiteboard({ base, path, streams }: { base: string; path: string; streams?: EventSourceFactory }) {
  const t = useT()
  const url = `${base}/whiteboards/${encodePath(path)}`
  const board = useBoard({ snapshotUrl: url, opsUrl: `${url}/ops`, liveUrl: `${url}/live`, factory: streams })
  const { members, cursors, now, sendCursor } = usePresence({
    liveUrl: `${url}/live`,
    cursorUrl: `${url}/cursor`,
    factory: streams,
  })
  const [view, setView] = useState<View>({ x: 0, y: 0, scale: 1 })
  const [closed, setClosed] = useState<'gone' | 'invalid' | null>(null)
  const viewRef = useRef(view)
  viewRef.current = view
  const stage = useRef<HTMLDivElement>(null)
  const pan = useRef<{ id: number; x: number; y: number; last: { x: number; y: number }; from: View } | null>(null)
  const waiting = board.status === 'connecting' || board.status === 'retrying'
  useLoadingStatus(waiting)

  useEffect(() => {
    const el = stage.current
    if (!el) return
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      const rect = el.getBoundingClientRect()
      const px = e.clientX - rect.left
      const py = e.clientY - rect.top
      const v = viewRef.current
      const scale = clamp(v.scale * (e.deltaY < 0 ? ZOOM_STEP : 1 / ZOOM_STEP))
      const next = { x: px / v.scale + v.x - px / scale, y: py / v.scale + v.y - py / scale, scale }
      viewRef.current = next
      setView(next)
      const p = pan.current
      if (p) pan.current = { ...p, x: p.last.x, y: p.last.y, from: next }
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [])

  const boardAt = (v: View, clientX: number, clientY: number) => {
    const rect = stage.current?.getBoundingClientRect()
    const px = rect ? clientX - rect.left : 0
    const py = rect ? clientY - rect.top : 0
    return { x: px / v.scale + v.x, y: py / v.scale + v.y }
  }

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return
    e.currentTarget.setPointerCapture?.(e.pointerId)
    pan.current = {
      id: e.pointerId,
      x: e.clientX,
      y: e.clientY,
      last: { x: e.clientX, y: e.clientY },
      from: viewRef.current,
    }
  }

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const p = pan.current
    if (!p || p.id !== e.pointerId) {
      const at = boardAt(viewRef.current, e.clientX, e.clientY)
      sendCursor(at.x, at.y)
      return
    }
    const next = {
      x: p.from.x - (e.clientX - p.x) / p.from.scale,
      y: p.from.y - (e.clientY - p.y) / p.from.scale,
      scale: p.from.scale,
    }
    const at = boardAt(next, e.clientX, e.clientY)
    sendCursor(at.x, at.y)
    viewRef.current = next
    setView(next)
    pan.current = { ...p, last: { x: e.clientX, y: e.clientY } }
  }

  const endPan = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (pan.current?.id === e.pointerId) pan.current = null
  }

  const dismiss = (
    <Button size="sm" variant="ghost" onClick={() => board.clearNotices()}>
      {t('ui.dismiss')}
    </Button>
  )
  const dismissStatus = (which: 'gone' | 'invalid') => (
    <Button size="sm" variant="ghost" onClick={() => setClosed(which)}>
      {t('ui.dismiss')}
    </Button>
  )

  return (
    <div className="wb-canvas">
      <div className="wb-canvas-top">
        <PresenceBar members={members} />
        {board.status === 'retrying' && <span className="wb-canvas-state">{t('whiteboard.canvas.retry')}</span>}
      </div>
      {board.replaced && (
        <Notice tone="warning" action={dismiss}>
          {t('whiteboard.canvas.replaced', { count: board.replaced.discarded })}
        </Notice>
      )}
      {board.refused && (
        <Notice tone="danger" action={dismiss}>
          {errorText(board.refused)}
        </Notice>
      )}
      {board.status === 'gone' && closed !== 'gone' && (
        <Notice tone="warning" action={dismissStatus('gone')}>
          {t('whiteboard.canvas.gone')}
        </Notice>
      )}
      {board.status === 'invalid' && closed !== 'invalid' && (
        <Notice tone="warning" action={dismissStatus('invalid')}>
          {t('whiteboard.canvas.invalid')}
        </Notice>
      )}
      <div
        className="wb-stage"
        ref={stage}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={endPan}
        onPointerCancel={endPan}
        onLostPointerCapture={endPan}
      >
        <svg
          className="wb-svg"
          role="img"
          aria-label={t('whiteboard.canvas.stage', { name: path.split('/').pop() ?? path })}
        >
          <g transform={`translate(${-view.x * view.scale} ${-view.y * view.scale}) scale(${view.scale})`}>
            {board.shapes.map((shape) => (
              <ShapeView key={shape.id} shape={shape} />
            ))}
          </g>
        </svg>
        <CursorLayer cursors={cursors} members={members} now={now} view={view} />
        {waiting && (
          <div className="wb-canvas-loading" aria-hidden="true">
            <Skeleton shape="block" />
          </div>
        )}
      </div>
    </div>
  )
}
