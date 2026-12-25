import {
  type FormEvent,
  type KeyboardEvent,
  type RefObject,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react'
import { type T, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Heading } from '../ui/Heading'
import { Select } from '../ui/Select'
import { Textarea } from '../ui/Textarea'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { type End, NEW_KINDS, type NewKind, type Shape, type ShapeEditor } from './shapeList'

const STEPS = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] } as const
const DIRECTIONS = [
  ['left', 'ArrowLeft'],
  ['right', 'ArrowRight'],
  ['up', 'ArrowUp'],
  ['down', 'ArrowDown'],
] as const

const DESCRIPTION_LENGTH = 500
const EDIT = { frame: 'whiteboard.shapes.rename', image: 'whiteboard.shapes.describe' } as const

const endName = (t: T, end: End) => end.text || t(`whiteboard.shapes.kind.${end.kind}`)

export function shapeName(t: T, shape: Shape): string {
  const kind = t(`whiteboard.shapes.kind.${shape.kind}`)
  const bare = shape.kind === 'image' ? t('whiteboard.shapes.undescribed') : kind
  const parts = [shape.label ? t('whiteboard.shapes.named', { kind, text: shape.label }) : bare]
  if (shape.from) parts.push(t('whiteboard.shapes.from', { name: endName(t, shape.from) }))
  if (shape.to) parts.push(t('whiteboard.shapes.to', { name: endName(t, shape.to) }))
  if (shape.locked) parts.push(t('whiteboard.shapes.locked'))
  return parts.join(', ')
}

export type ShapesPanelProps = {
  id: string
  editor: ShapeEditor
  canWrite: boolean
  toggle: RefObject<HTMLButtonElement | null>
}

export function ShapesPanel({ id, editor, canWrite, toggle }: ShapesPanelProps) {
  const t = useT()
  const { shapes, selected } = useSyncExternalStore(editor.subscribe, editor.read)
  const [editing, setEditing] = useState<string | null>(null)
  const [said, setSaid] = useState('')
  const list = useRef<HTMLUListElement>(null)
  const place = useRef<{ id: string; at: number } | null>(null)
  const wanted = useRef<string | null>(null)
  const chosen = selected.size === 1 ? shapes.find((shape) => selected.has(shape.id)) : undefined

  const button = (shape: string) =>
    list.current?.querySelector<HTMLButtonElement>(`[data-shape="${CSS.escape(shape)}"]`)

  useLayoutEffect(() => {
    if (wanted.current && button(wanted.current)) {
      button(wanted.current)?.focus()
      wanted.current = null
      return
    }
    const last = place.current
    if (!last || shapes.some((shape) => shape.id === last.id)) return
    place.current = null
    const active = document.activeElement
    if (active && active !== document.body) return
    const next = shapes[Math.min(last.at, shapes.length - 1)]
    if (next) button(next.id)?.focus()
    else toggle.current?.focus()
  })

  useEffect(() => {
    if (editing && !shapes.some((shape) => shape.id === editing)) setEditing(null)
  }, [editing, shapes])

  const remove = (shape: Shape) => {
    const at = shapes.indexOf(shape)
    const next = shapes[at + 1] ?? shapes[at - 1]
    editor.remove(shape.id)
    setSaid(t('whiteboard.shapes.said.deleted', { name: shapeName(t, shape) }))
    place.current = null
    if (next) button(next.id)?.focus()
    else toggle.current?.focus()
  }
  const move = (shape: Shape, step: readonly [number, number], far: boolean) => {
    editor.move(shape.id, step[0], step[1], far)
    setSaid('')
  }
  const arrange = (shape: Shape, to: 'front' | 'back') => {
    editor.arrange(shape.id, to)
    wanted.current = null
    setSaid(t(`whiteboard.shapes.said.${to}`, { name: shapeName(t, shape) }))
  }
  const done = (shape: Shape) => {
    setEditing(null)
    wanted.current = shape.id
  }

  const onRowKey = (event: KeyboardEvent, shape: Shape) => {
    if (event.key === 'Escape') {
      editor.select(null)
      return
    }
    if (!canWrite || shape.locked || event.ctrlKey || event.metaKey || event.altKey) return
    const step = STEPS[event.key as keyof typeof STEPS]
    if (step) move(shape, step, event.shiftKey)
    else if (event.key === 'Delete' || event.key === 'Backspace') remove(shape)
    else return
    event.preventDefault()
  }

  const onKey = (event: KeyboardEvent) => {
    if (!canWrite || !(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 'z') return
    if (event.target instanceof HTMLTextAreaElement) return
    event.preventDefault()
    editor.undo(event.shiftKey)
  }

  return (
    <aside className="wb-shapes" id={id} aria-label={t('whiteboard.shapes.title')} onKeyDown={onKey}>
      <Heading level={2} size="subsection">
        {t('whiteboard.shapes.title')}
      </Heading>
      <p className="wb-shapes-hint">{t(canWrite ? 'whiteboard.shapes.hint' : 'whiteboard.shapes.readerHint')}</p>
      {canWrite && (
        <AddShape
          onAdd={(kind, text) => {
            const made = editor.add(kind, text)
            if (!made) return
            wanted.current = made
            setSaid(t('whiteboard.shapes.said.added', { kind: t(`whiteboard.shapes.kind.${kind}`) }))
          }}
        />
      )}
      {shapes.length === 0 ? (
        <p className="wb-shapes-hint">{t('whiteboard.shapes.empty')}</p>
      ) : (
        <ul className="wb-shapes-list" ref={list} aria-label={t('whiteboard.shapes.list')}>
          {shapes.map((shape, at) => (
            <li key={shape.id}>
              <button
                type="button"
                className="ui-control wb-shape"
                data-shape={shape.id}
                aria-pressed={selected.has(shape.id)}
                onClick={() => editor.select(shape.id)}
                onKeyDown={(event) => onRowKey(event, shape)}
                onFocus={() => {
                  place.current = { id: shape.id, at }
                }}
              >
                {shapeName(t, shape)}
              </button>
              {canWrite && chosen?.id === shape.id && editing !== shape.id && (
                <Actions
                  shape={shape}
                  onEdit={() => setEditing(shape.id)}
                  onMove={(step, far) => move(shape, step, far)}
                  onArrange={(to) => arrange(shape, to)}
                  onDelete={() => remove(shape)}
                  onUnlock={() => {
                    editor.unlock(shape.id)
                    wanted.current = shape.id
                  }}
                />
              )}
              {canWrite && editing === shape.id && (
                <EditText
                  image={shape.kind === 'image'}
                  value={shape.text}
                  onCancel={() => done(shape)}
                  onSave={(text) => {
                    editor.write(shape.id, text)
                    done(shape)
                    setSaid(t('whiteboard.shapes.said.saved'))
                  }}
                />
              )}
            </li>
          ))}
        </ul>
      )}
      <VisuallyHidden status>{said}</VisuallyHidden>
    </aside>
  )
}

type ActionsProps = {
  shape: Shape
  onEdit: () => void
  onMove: (step: readonly [number, number], far: boolean) => void
  onArrange: (to: 'front' | 'back') => void
  onDelete: () => void
  onUnlock: () => void
}

function Actions({ shape, onEdit, onMove, onArrange, onDelete, onUnlock }: ActionsProps) {
  const t = useT()
  const label = t('whiteboard.shapes.actions', { name: shapeName(t, shape) })
  if (shape.locked) {
    return (
      <fieldset className="wb-shape-actions" aria-label={label}>
        <Button size="sm" onClick={onUnlock}>
          {t('whiteboard.shapes.unlock')}
        </Button>
      </fieldset>
    )
  }
  return (
    <fieldset className="wb-shape-actions" aria-label={label}>
      {shape.canHoldText && (
        <Button size="sm" icon="edit" onClick={onEdit}>
          {t(EDIT[shape.kind as keyof typeof EDIT] ?? 'whiteboard.shapes.edit')}
        </Button>
      )}
      {DIRECTIONS.map(([name, key]) => (
        <Button key={name} size="sm" onClick={(event) => onMove(STEPS[key], !event.shiftKey)}>
          {t(`whiteboard.shapes.move.${name}`)}
        </Button>
      ))}
      <Button size="sm" onClick={() => onArrange('front')}>
        {t('whiteboard.shapes.front')}
      </Button>
      <Button size="sm" onClick={() => onArrange('back')}>
        {t('whiteboard.shapes.back')}
      </Button>
      <Button size="sm" variant="danger" onClick={onDelete}>
        {t('whiteboard.shapes.delete')}
      </Button>
    </fieldset>
  )
}

function EditText({
  image,
  value,
  onSave,
  onCancel,
}: {
  image: boolean
  value: string
  onSave: (text: string) => void
  onCancel: () => void
}) {
  const t = useT()
  const [text, setText] = useState(value)
  const save = (event: FormEvent) => {
    event.preventDefault()
    onSave(text)
  }
  return (
    <form
      className="wb-shape-form"
      onSubmit={save}
      onKeyDown={(event) => {
        if (event.key !== 'Escape') return
        event.stopPropagation()
        onCancel()
      }}
    >
      <Field
        label={t(image ? 'whiteboard.shapes.description' : 'whiteboard.shapes.text')}
        hint={image ? t('whiteboard.shapes.descriptionHint') : undefined}
      >
        <Textarea
          autoFocus
          value={text}
          maxLength={image ? DESCRIPTION_LENGTH : undefined}
          onChange={(event) => setText(event.target.value)}
        />
      </Field>
      <div className="wb-shape-actions">
        <Button type="submit" size="sm" variant="primary">
          {t('whiteboard.shapes.save')}
        </Button>
        <Button size="sm" variant="ghost" onClick={onCancel}>
          {t('whiteboard.shapes.cancel')}
        </Button>
      </div>
    </form>
  )
}

function AddShape({ onAdd }: { onAdd: (kind: NewKind, text: string) => void }) {
  const t = useT()
  const [kind, setKind] = useState<NewKind>('note')
  const [text, setText] = useState('')
  const [open, setOpen] = useState(false)
  const id = useId()
  const [missing, setMissing] = useState(false)
  const add = (event: FormEvent) => {
    event.preventDefault()
    if (kind === 'text' && !text.trim()) {
      setMissing(true)
      return
    }
    onAdd(kind, text.trim())
    setText('')
    setMissing(false)
  }
  return (
    <>
      <Button
        className="wb-shapes-add"
        size="sm"
        icon="plus"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => setOpen(!open)}
      >
        {t('whiteboard.shapes.add')}
      </Button>
      {open && (
        <form className="wb-shape-form" onSubmit={add} id={id} aria-label={t('whiteboard.shapes.add')}>
          <Field label={t('whiteboard.shapes.kindLabel')}>
            <Select
              value={kind}
              onChange={(event) => {
                setKind(event.target.value as NewKind)
                setMissing(false)
              }}
            >
              {NEW_KINDS.map((each) => (
                <option key={each} value={each}>
                  {t(`whiteboard.shapes.kind.${each}`)}
                </option>
              ))}
            </Select>
          </Field>
          <Field label={t('whiteboard.shapes.text')} error={missing ? t('whiteboard.shapes.textMissing') : undefined}>
            <Textarea rows={2} value={text} onChange={(event) => setText(event.target.value)} />
          </Field>
          <Button type="submit" size="sm" variant="primary">
            {t('whiteboard.shapes.addIt')}
          </Button>
        </form>
      )}
    </>
  )
}
