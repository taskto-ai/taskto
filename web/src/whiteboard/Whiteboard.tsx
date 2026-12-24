import { lazy, Suspense, useCallback, useId, useRef, useState, useSyncExternalStore } from 'react'
import { errorText } from '../api'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { useT } from '../i18n'
import { encodePath } from '../knowledge/docs'
import { useLoadingStatus } from '../knowledge/loading'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import type { Dropped, ShapeList } from './ExcalidrawCanvas'
import { PresenceBar } from './PresenceBar'
import { NOTHING, type ShapeEditor } from './shapeList'
import type { BoardStatus } from './sync'
import { useBoard } from './useBoard'
import { usePresence } from './usePresence'
import './Whiteboard.css'

declare const __EXCALIDRAW_ASSET_PATH__: string

const Canvas = lazy(() => {
  Object.assign(window, { EXCALIDRAW_ASSET_PATH: __EXCALIDRAW_ASSET_PATH__ })
  return import('./ExcalidrawCanvas')
})

const ENDED = ['gone', 'invalid', 'large', 'outdated'] as const

export type WhiteboardProps = { base: string; path: string; canWrite: boolean; streams?: EventSourceFactory }

export function Whiteboard({ base, path, canWrite, streams }: WhiteboardProps) {
  const t = useT()
  const url = `${base}/whiteboards/${encodePath(path)}`
  const file = path.split('/').pop() ?? path
  const name = file.replace(/\.whiteboard\.json$/, '')
  const board = useBoard({
    name,
    snapshotUrl: url,
    opsUrl: `${url}/ops`,
    liveUrl: `${url}/live`,
    canWrite,
    factory: streams,
  })
  const { sendCursor, ...people } = usePresence({
    liveUrl: `${url}/live`,
    cursorUrl: `${url}/cursor`,
    factory: streams,
  })
  const [dropped, setDropped] = useState<Dropped | null>(null)
  const [shapes, setShapes] = useState<ShapeList | null>(null)
  const [listed, setListed] = useState(false)
  const listButton = useRef<HTMLButtonElement>(null)
  const listId = useId()
  const [closed, setClosed] = useState<BoardStatus | null>(null)
  const ended = ENDED.find((status) => status === board.status) ?? null
  const editable = canWrite && !board.readOnly && !ended
  const waiting = !board.opening && !ended
  useLoadingStatus(waiting)
  const onDropped = useCallback((what: Dropped) => setDropped(what), [])

  const dismiss = (onClick: () => void) => (
    <Button size="sm" variant="ghost" onClick={onClick}>
      {t('ui.dismiss')}
    </Button>
  )
  const reload = (
    <Button size="sm" variant="ghost" onClick={() => window.location.reload()}>
      {t('whiteboard.canvas.reload')}
    </Button>
  )
  const loading = (
    <div className="wb-canvas-loading" aria-hidden="true">
      <Skeleton shape="block" />
    </div>
  )

  return (
    <div className="wb-canvas">
      <div className="wb-canvas-top">
        <Button
          ref={listButton}
          size="sm"
          icon="rows"
          aria-expanded={listed && shapes !== null}
          aria-controls={listId}
          disabled={!shapes}
          onClick={() => setListed(!listed)}
        >
          <ShapesLabel editor={shapes?.editor ?? null} />
        </Button>
        <span className="wb-canvas-state" role="status">
          {board.status === 'retrying' && t('whiteboard.canvas.retry')}
          {board.status === 'saving' && t('whiteboard.canvas.saving')}
          {board.status !== 'retrying' && !canWrite && t('whiteboard.canvas.reader')}
        </span>
        <PresenceBar members={people.members} />
      </div>
      <div className="wb-body">
        {listed && shapes && (
          <shapes.Panel id={listId} editor={shapes.editor} canWrite={editable} toggle={listButton} />
        )}
        <section className="wb-stage" aria-label={t('whiteboard.canvas.stage', { name: file })}>
          {waiting && loading}
          {board.opening && board.sync && (
            <Suspense fallback={loading}>
              <Canvas
                key={url}
                opening={board.opening}
                sync={board.sync}
                canWrite={editable}
                name={name}
                people={people}
                onPointer={sendCursor}
                onDropped={onDropped}
                onShapes={setShapes}
              />
            </Suspense>
          )}
          <div className="wb-notices">
            {board.replaced && (
              <Notice tone="warning" action={dismiss(board.clearNotices)}>
                {t('whiteboard.canvas.replaced', { count: board.replaced.discarded })}
              </Notice>
            )}
            {board.refused && (
              <Notice tone="danger" action={dismiss(board.clearNotices)}>
                {t('whiteboard.canvas.refused', { reason: errorText(board.refused) })}
              </Notice>
            )}
            {dropped && (
              <Notice tone="warning" action={dismiss(() => setDropped(null))}>
                {t(`whiteboard.canvas.dropped.${dropped}`)}
              </Notice>
            )}
            {ended && closed !== ended && (
              <Notice tone="warning" action={ended === 'outdated' ? reload : dismiss(() => setClosed(ended))}>
                {t(`whiteboard.canvas.${ended}`)}
              </Notice>
            )}
          </div>
        </section>
      </div>
    </div>
  )
}

const NONE: Pick<ShapeEditor, 'subscribe' | 'read'> = { subscribe: () => () => undefined, read: () => NOTHING }

function ShapesLabel({ editor }: { editor: ShapeEditor | null }) {
  const t = useT()
  const { subscribe, read } = editor ?? NONE
  const { shapes } = useSyncExternalStore(subscribe, read)
  return t('whiteboard.shapes.open', { n: shapes.length })
}
