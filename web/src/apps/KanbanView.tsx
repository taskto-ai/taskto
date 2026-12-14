import { createComponentImplementation, useSignalValue } from '@a2ui/react/v0_9'
import { CommonSchemas } from '@a2ui/web_core/v0_9'
import { type DragEvent, type ReactNode, useRef, useState } from 'react'
import { z } from 'zod'
import { useFormat, useT } from '../i18n'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import {
  type ActionDispatcher,
  type FieldType,
  fieldValueText,
  type Item,
  readItems,
  useDispatch,
} from './collectionView'
import './KanbanView.css'

const FIELD_TYPES = ['string', 'number', 'boolean', 'date', 'time', 'choice', 'barcode'] as const
const CALENDAR_DATE = /^\d{4}-\d{2}-\d{2}$/
const NONE = ''

type ChoiceOption = { value: string; label: string }
type ChoiceField = { options?: ChoiceOption[]; required?: boolean }
type Detail = { field: string; label: string; type?: FieldType }

export const KanbanApi = {
  name: 'Kanban',
  schema: z
    .object({
      items: CommonSchemas.DynamicValue,
      field: z.string(),
      move: z.string().optional(),
      open: z.string().optional(),
      title: z.string(),
      details: z
        .array(
          z
            .object({
              field: z.string(),
              label: CommonSchemas.DynamicString,
              type: z.enum(FIELD_TYPES).optional(),
            })
            .strict(),
        )
        .optional(),
      label: CommonSchemas.DynamicString,
      accessibility: CommonSchemas.AccessibilityAttributes.optional(),
      weight: z.number().optional(),
    })
    .strict(),
}

function valueType(
  name: string,
  value: unknown,
  declared: FieldType | undefined,
  info: ChoiceField | undefined,
  group: string,
): FieldType | undefined {
  if (declared) return declared
  if (info?.options || name === group) return 'choice'
  if (typeof value === 'number') return 'number'
  if (typeof value === 'boolean') return 'boolean'
  if (typeof value === 'string' && CALENDAR_DATE.test(value)) return 'date'
  return undefined
}

function KanbanColumn({
  label,
  count,
  over,
  cards,
  onDragOver,
  onDrop,
}: {
  label: string
  count: string
  over: boolean
  cards: ReactNode
  onDragOver: (event: DragEvent) => void
  onDrop: (event: DragEvent) => void
}) {
  return (
    <div className="ui-app-kanban-column" data-over={over ? '' : undefined}>
      <div className="ui-app-kanban-head" aria-hidden="true">
        <span>{label}</span>
        <span className="ui-app-kanban-count">{count}</span>
      </div>
      <ul className="ui-app-kanban-cards" aria-label={`${label} ${count}`} onDragOver={onDragOver} onDrop={onDrop}>
        {cards}
      </ul>
    </div>
  )
}

function KanbanView({
  items,
  field,
  titleField,
  titleInfo,
  details,
  caption,
  move,
  open,
  info,
  context,
}: {
  items: unknown
  field: string
  titleField: string
  titleInfo: ChoiceField | undefined
  details: readonly Detail[]
  caption: string
  move: string | undefined
  open: string | undefined
  info: ChoiceField | undefined
  context: ActionDispatcher
}) {
  const t = useT()
  const f = useFormat()
  const dispatch = useDispatch(context)
  const dragged = useRef<Item | null>(null)
  const [over, setOver] = useState<string | undefined>(undefined)
  const pending = useRef(new Set<number>())
  const [busy, setBusy] = useState<ReadonlySet<number>>(() => new Set())
  const rows = readItems(items)
  const options = info?.options ?? []
  const required = info?.required === true
  const columnOf = (item: Item): string => {
    const value = item[field]
    return typeof value === 'string' && options.some((option) => option.value === value) ? value : NONE
  }
  const textOf = (item: Item, name: string, declared?: FieldType) =>
    fieldValueText(
      item,
      name,
      valueType(name, item[name], declared, name === titleField ? titleInfo : undefined, field),
      f,
      t,
    )
  const moveTo = (item: Item, option: string | null) => {
    if (!move || item.id < 0 || pending.current.has(item.id)) return
    if ((option ?? NONE) === columnOf(item)) return
    pending.current.add(item.id)
    setBusy(new Set(pending.current))
    void dispatch(move, { id: item.id, [field]: option }).finally(() => {
      pending.current.delete(item.id)
      setBusy(new Set(pending.current))
    })
  }
  const allowDrop = (key: string) => Boolean(move) && (key !== NONE || !required)
  const dragOver = (event: DragEvent, key: string) => {
    if (!dragged.current || !allowDrop(key)) return
    event.preventDefault()
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
    setOver(key)
  }
  const drop = (event: DragEvent, key: string) => {
    event.preventDefault()
    const item = dragged.current
    dragged.current = null
    setOver(undefined)
    if (!item || !allowDrop(key)) return
    moveTo(item, key === NONE ? null : key)
  }
  const columns = [
    ...options.map((option) => ({ key: option.value, label: option.label })),
    ...(!required || rows.some((item) => columnOf(item) === NONE)
      ? [{ key: NONE, label: t('apps.kanban.none', { field }) }]
      : []),
  ]
  return (
    <section className="ui-app-kanban" aria-label={caption}>
      {columns.map((column) => {
        const cards = rows.filter((item) => columnOf(item) === column.key)
        return (
          <KanbanColumn
            key={column.key}
            label={column.label}
            count={t('apps.kanban.count', { count: f.number(cards.length) })}
            over={over === column.key}
            onDragOver={(event) => dragOver(event, column.key)}
            onDrop={(event) => drop(event, column.key)}
            cards={cards.map((item) => {
              const title = textOf(item, titleField) || String(item.id)
              const opens = Boolean(open) && item.id > 0
              const targets = columns.filter(
                (target) => target.key !== column.key && (target.key !== NONE || !required),
              )
              return (
                <li
                  key={item.id}
                  className="ui-app-kanban-card"
                  data-opens={opens ? '' : undefined}
                  onClick={(event) => {
                    if (!open || !opens) return
                    const target = event.target as Element
                    if (!event.currentTarget.contains(target) || target.closest('.ui-app-kanban-actions')) return
                    if (window.getSelection()?.toString()) return
                    void dispatch(open, { id: item.id })
                  }}
                  draggable={Boolean(move) && item.id > 0}
                  aria-busy={busy.has(item.id) || undefined}
                  onDragStart={(event) => {
                    if (!move || item.id < 0) return
                    event.dataTransfer?.setData('text/plain', title)
                    if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move'
                    dragged.current = item
                  }}
                  onDragEnd={() => {
                    dragged.current = null
                    setOver(undefined)
                  }}
                >
                  <h3 className="ui-app-kanban-title">
                    {opens ? (
                      <button type="button" className="ui-app-kanban-open">
                        {title}
                      </button>
                    ) : (
                      title
                    )}
                  </h3>
                  {details.map((detail) => {
                    const line = textOf(item, detail.field, detail.type)
                    return line ? (
                      <p key={detail.field} className="ui-app-kanban-detail">
                        {line}
                      </p>
                    ) : null
                  })}
                  {move && targets.length > 0 && item.id > 0 && (
                    <div className="ui-app-kanban-actions">
                      <Menu>
                        <MenuButton size="sm" icon="move" label={t('apps.kanban.moveTo', { column: title })} />
                        <MenuList>
                          {targets.map((target) => (
                            <MenuItem
                              key={target.key}
                              onSelect={() => moveTo(item, target.key === NONE ? null : target.key)}
                            >
                              {t('apps.kanban.moveTo', { column: target.label })}
                            </MenuItem>
                          ))}
                        </MenuList>
                      </Menu>
                    </div>
                  )}
                  {busy.has(item.id) && <VisuallyHidden>{t('apps.kanban.moving')}</VisuallyHidden>}
                </li>
              )
            })}
          />
        )
      })}
    </section>
  )
}

export const KanbanComponent = createComponentImplementation(KanbanApi, ({ props, context }) => {
  const info = useSignalValue(context.dataContext.dataModel.getSignal<ChoiceField>(`/_fields/${props.field}`))
  const titleInfo = useSignalValue(context.dataContext.dataModel.getSignal<ChoiceField>(`/_fields/${props.title}`))
  return (
    <KanbanView
      items={props.items}
      field={props.field}
      titleField={props.title}
      titleInfo={titleInfo ?? undefined}
      details={props.details ?? []}
      caption={props.label}
      move={props.move}
      open={props.open}
      info={info ?? undefined}
      context={context}
    />
  )
})
