import { type PointerEvent as ReactPointerEvent, useEffect, useRef, useState } from 'react'
import { errorText, type WhiteboardShape } from '../api'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { type T, useT } from '../i18n'
import { encodePath } from '../knowledge/docs'
import { useLoadingStatus } from '../knowledge/loading'
import { Button } from '../ui/Button'
import { Input } from '../ui/Input'
import type { LabelHue } from '../ui/Label'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { CursorLayer, type View } from './CursorLayer'
import { PresenceBar } from './PresenceBar'
import { ShapeView } from './shape'
import {
  type Corner,
  corners,
  HANDLE_PX,
  hitCorner,
  hitShape,
  moveSet,
  newShapeId,
  resizeSet,
  shapeFromDrag,
  shapeTypeKey,
  type Tool,
  Toolbar,
} from './tools'
import { useBoard } from './useBoard'
import { usePresence } from './usePresence'
import './Whiteboard.css'

const MIN_SCALE = 0.2
const MAX_SCALE = 5
const ZOOM_STEP = 1.1
const DRAG_PX = 4

const clamp = (scale: number) => Math.min(MAX_SCALE, Math.max(MIN_SCALE, scale))

type Gesture =
  | { kind: 'pan'; id: number; x: number; y: number; last: { x: number; y: number }; from: View; moved: boolean }
  | {
      kind: 'draw'
      id: number
      tool: 'sticky' | 'rect' | 'ellipse' | 'arrow' | 'draw'
      from: { x: number; y: number }
      points: Array<[number, number]>
    }
  | { kind: 'move'; id: number; shape: WhiteboardShape; from: { x: number; y: number } }
  | { kind: 'resize'; id: number; shape: WhiteboardShape; corner: Corner }

type Editing = { id: string | null; x: number; y: number; value: string }

const shapeName = (t: T, shape: WhiteboardShape) => {
  const key = shapeTypeKey(shape.type)
  if (!key) return shape.id
  const label = t(key)
  const first = (shape.text ?? '').split('\n')[0]
  return first ? `${label}: ${first}` : label
}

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
  const [tool, setTool] = useState<Tool>('select')
  const [color, setColor] = useState<LabelHue>('amber')
  const [selected, setSelected] = useState<string | null>(null)
  const [draft, setDraft] = useState<WhiteboardShape | null>(null)
  const [editing, setEditing] = useState<Editing | null>(null)
  const stage = useRef<HTMLDivElement>(null)
  const gesture = useRef<Gesture | null>(null)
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
      const g = gesture.current
      if (g && g.kind === 'pan') gesture.current = { ...g, x: g.last.x, y: g.last.y, from: next }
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

  const selectedShape = selected === null ? null : (board.shapes.find((s) => s.id === selected) ?? null)

  const openText = (shape: WhiteboardShape | null, at: { x: number; y: number }) => {
    const v = viewRef.current
    setEditing({
      id: shape?.id ?? null,
      x: (at.x - v.x) * v.scale,
      y: (at.y - v.y) * v.scale,
      value: shape?.text ?? '',
    })
  }

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0 && e.button !== 1) return
    if (editing) setEditing(null)
    const at = boardAt(viewRef.current, e.clientX, e.clientY)
    if (e.button === 1) {
      e.currentTarget.setPointerCapture?.(e.pointerId)
      gesture.current = {
        kind: 'pan',
        id: e.pointerId,
        x: e.clientX,
        y: e.clientY,
        last: { x: e.clientX, y: e.clientY },
        from: viewRef.current,
        moved: false,
      }
      return
    }
    if (tool === 'select') {
      const corner = selectedShape && hitCorner(selectedShape, at, view.scale)
      if (selectedShape && corner) {
        e.currentTarget.setPointerCapture?.(e.pointerId)
        gesture.current = { kind: 'resize', id: e.pointerId, shape: selectedShape, corner }
        return
      }
      const hit = hitShape(board.shapes, at, view.scale)
      if (hit) {
        e.currentTarget.setPointerCapture?.(e.pointerId)
        setSelected(hit.id)
        gesture.current = { kind: 'move', id: e.pointerId, shape: hit, from: at }
        return
      }
      e.currentTarget.setPointerCapture?.(e.pointerId)
      gesture.current = {
        kind: 'pan',
        id: e.pointerId,
        x: e.clientX,
        y: e.clientY,
        last: { x: e.clientX, y: e.clientY },
        from: viewRef.current,
        moved: false,
      }
      return
    }
    if (tool === 'text') {
      openText(null, at)
      return
    }
    e.currentTarget.setPointerCapture?.(e.pointerId)
    gesture.current = { kind: 'draw', id: e.pointerId, tool, from: at, points: [[at.x, at.y]] }
  }

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const g = gesture.current
    if (!g || g.id !== e.pointerId) {
      const at = boardAt(viewRef.current, e.clientX, e.clientY)
      sendCursor(at.x, at.y)
      return
    }
    if (g.kind === 'pan') {
      if (Math.abs(e.clientX - g.x) + Math.abs(e.clientY - g.y) > DRAG_PX) g.moved = true
      g.last = { x: e.clientX, y: e.clientY }
      if (!g.moved) {
        const at = boardAt(viewRef.current, e.clientX, e.clientY)
        sendCursor(at.x, at.y)
        return
      }
      const next = {
        x: g.from.x - (e.clientX - g.x) / g.from.scale,
        y: g.from.y - (e.clientY - g.y) / g.from.scale,
        scale: g.from.scale,
      }
      viewRef.current = next
      setView(next)
      const at = boardAt(next, e.clientX, e.clientY)
      sendCursor(at.x, at.y)
      return
    }
    const at = boardAt(viewRef.current, e.clientX, e.clientY)
    sendCursor(at.x, at.y)
    if (g.kind === 'draw') {
      g.points.push([at.x, at.y])
      setDraft(shapeFromDrag(g.tool, color, '', g.from, at, g.points))
      return
    }
    if (g.kind === 'move') {
      setDraft({ ...g.shape, ...moveSet(g.shape, at.x - g.from.x, at.y - g.from.y) })
      return
    }
    setDraft({ ...g.shape, ...resizeSet(g.shape, g.corner, at) })
  }

  const onPointerUp = (e: ReactPointerEvent<HTMLDivElement>) => {
    const g = gesture.current
    if (g?.id !== e.pointerId) return
    const at = boardAt(viewRef.current, e.clientX, e.clientY)
    gesture.current = null
    setDraft(null)
    if (g.kind === 'pan') {
      if (!g.moved && tool === 'select') setSelected(null)
      return
    }
    if (g.kind === 'draw') {
      const last = g.points[g.points.length - 1]
      const points = last[0] === at.x && last[1] === at.y ? g.points : [...g.points, [at.x, at.y] as [number, number]]
      const shape = shapeFromDrag(g.tool, color, newShapeId(), g.from, at, points)
      if (!shape) return
      board.send([{ op: 'add', shape }])
      if (g.tool === 'sticky') {
        setSelected(shape.id)
        openText(shape, { x: shape.x, y: shape.y })
      } else {
        setSelected(shape.id)
      }
      return
    }
    if (g.kind === 'move') {
      if (at.x === g.from.x && at.y === g.from.y) return
      board.send([{ op: 'update', id: g.shape.id, set: moveSet(g.shape, at.x - g.from.x, at.y - g.from.y) }])
      return
    }
    const set = resizeSet(g.shape, g.corner, at)
    board.send([{ op: 'update', id: g.shape.id, set }])
  }

  const endGesture = (e: ReactPointerEvent<HTMLDivElement>) => {
    const g = gesture.current
    if (!g || g.id !== e.pointerId) return
    gesture.current = null
    setDraft(null)
  }

  const onDoubleClick = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (tool !== 'select') return
    const at = boardAt(viewRef.current, e.clientX, e.clientY)
    const hit = hitShape(board.shapes, at, view.scale)
    if (hit && (hit.type === 'sticky' || hit.type === 'text')) {
      setSelected(hit.id)
      openText(hit, at)
    }
  }

  const commitText = () => {
    const edit = editing
    if (!edit) return
    setEditing(null)
    if (!edit.value.trim()) return
    if (edit.id) {
      board.send([{ op: 'update', id: edit.id, set: { text: edit.value } }])
      return
    }
    const v = viewRef.current
    const at = { x: edit.x / v.scale + v.x, y: edit.y / v.scale + v.y }
    const shape: WhiteboardShape = {
      id: newShapeId(),
      type: 'text',
      x: at.x,
      y: at.y,
      w: 0,
      h: 0,
      rotation: 0,
      color,
      text: edit.value,
    }
    board.send([{ op: 'add', shape }])
    setSelected(shape.id)
  }

  const onDelete = () => {
    if (!selected) return
    board.send([{ op: 'delete', id: selected }])
    setSelected(null)
  }

  const onOrder = (to: 'front' | 'back') => {
    if (!selected) return
    board.send([{ op: 'order', id: selected, to }])
  }

  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Escape') {
      setEditing(null)
      setSelected(null)
      return
    }
    if (editing) return
    if (!selected) return
    if (e.key === 'Delete' || e.key === 'Backspace') {
      e.preventDefault()
      onDelete()
      return
    }
    if (e.key === 'ArrowUp' || e.key === 'ArrowDown' || e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
      const shape = selectedShape
      if (!shape) return
      e.preventDefault()
      const step = e.shiftKey ? 10 : 1
      const dx = e.key === 'ArrowLeft' ? -step : e.key === 'ArrowRight' ? step : 0
      const dy = e.key === 'ArrowUp' ? -step : e.key === 'ArrowDown' ? step : 0
      board.send([{ op: 'update', id: shape.id, set: moveSet(shape, dx, dy) }])
    }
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

  const handleSize = HANDLE_PX / view.scale

  return (
    <div className="wb-canvas">
      <div className="wb-canvas-top">
        <Toolbar
          tool={tool}
          color={color}
          selected={selected}
          onTool={setTool}
          onColor={setColor}
          onDelete={onDelete}
          onOrder={onOrder}
        />
        <div className="wb-canvas-side">
          {board.status === 'retrying' && <span className="wb-canvas-state">{t('whiteboard.canvas.retry')}</span>}
          <PresenceBar members={members} />
        </div>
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
        tabIndex={0}
        role="application"
        aria-label={t('whiteboard.canvas.stage', { name: path.split('/').pop() ?? path })}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onPointerCancel={endGesture}
        onLostPointerCapture={endGesture}
        onDoubleClick={onDoubleClick}
        onKeyDown={onKeyDown}
      >
        <svg className="wb-svg" aria-hidden="true">
          <g transform={`translate(${-view.x * view.scale} ${-view.y * view.scale}) scale(${view.scale})`}>
            {board.shapes.map((shape) => (
              <ShapeView key={shape.id} shape={shape} />
            ))}
            {draft && <ShapeView shape={draft} />}
            {selectedShape &&
              Object.values(corners(selectedShape)).map((c) => (
                <rect
                  key={`${c.x},${c.y}`}
                  className="wb-handle"
                  x={c.x - handleSize / 2}
                  y={c.y - handleSize / 2}
                  width={handleSize}
                  height={handleSize}
                />
              ))}
          </g>
        </svg>
        <ul className="wb-a11y-shapes" aria-label={t('whiteboard.canvas.shapes')}>
          {board.shapes.map((shape) => (
            <li key={shape.id}>
              <button type="button" aria-pressed={selected === shape.id} onClick={() => setSelected(shape.id)}>
                {shapeName(t, shape)}
              </button>
            </li>
          ))}
        </ul>
        {editing && (
          <Input
            className="wb-text-input"
            style={{ insetInlineStart: editing.x, insetBlockStart: editing.y }}
            aria-label={t('whiteboard.tools.textLabel')}
            autoFocus
            value={editing.value}
            onChange={(e) => setEditing({ ...editing, value: e.target.value })}
            onPointerDown={(e) => e.stopPropagation()}
            onPointerMove={(e) => e.stopPropagation()}
            onPointerUp={(e) => e.stopPropagation()}
            onDoubleClick={(e) => e.stopPropagation()}
            onKeyDown={(e) => {
              if (e.key === 'Enter') commitText()
              if (e.key === 'Escape') setEditing(null)
            }}
            onBlur={commitText}
          />
        )}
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
