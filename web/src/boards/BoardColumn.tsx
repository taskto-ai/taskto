import type { Card } from '../api'
import { type Format, useT } from '../i18n'
import { Heading } from '../ui/Heading'
import { IconButton } from '../ui/IconButton'
import { AddCard } from './AddCard'
import { BoardCard } from './BoardCard'
import type { Column } from './columns'
import { type CardDrag, landing } from './drag'
import { useFocusBack } from './focus'
import { StatusDot } from './StatusDot'

export function BoardColumn({
  column: col,
  cards: inColumn,
  all,
  url,
  canWrite,
  open,
  filtering,
  today,
  f,
  drag,
  adding,
  onAdding,
  onOpen,
  onAdded,
}: {
  column: Column
  cards: Card[]
  all: Card[]
  url: string
  canWrite: boolean
  open: number | null
  filtering: boolean
  today: string
  f: Format
  drag: CardDrag
  adding: boolean
  onAdding: (adding: boolean) => void
  onOpen: (id: number) => void
  onAdded: (c: Card) => void
}) {
  const t = useT()
  const name = t(col.label)
  const addButton = useFocusBack<HTMLButtonElement>(adding)
  return (
    <section
      className="ui-board-column"
      aria-label={name}
      data-column={col.id}
      data-drop={(drag.dragged && drag.over === col.id) || undefined}
      onDragOver={(e) => drag.dragOver(e, col.id)}
      onDragLeave={drag.leave}
      onDrop={(e) => drag.drop(e, col.id)}
    >
      <div className="ui-board-column-head">
        <StatusDot column={col.id} />
        <Heading level={2} size="subsection" className="ui-board-column-name">
          {name} <span className="ui-board-count">{f.number(inColumn.length)}</span>
        </Heading>
        {canWrite && (
          <IconButton
            ref={addButton}
            icon="plus"
            size="sm"
            label={t('boards.addCardTo', { column: name })}
            aria-expanded={adding}
            onClick={() => onAdding(!adding)}
          />
        )}
      </div>
      {all.length === 0 && !filtering && <p className="ui-board-hint">{t(`boards.columnHints.${col.id}`)}</p>}
      {inColumn.length > 0 ? (
        <ul className="ui-board-cards">
          {inColumn.map((c) => (
            <BoardCard
              key={c.id}
              card={c}
              all={all}
              shownInColumn={inColumn}
              canWrite={canWrite}
              current={c.id === open}
              dragged={drag.dragged?.id === c.id}
              landing={landing(drag.mark, col.id, c, inColumn)}
              today={today}
              f={f}
              onDragStart={(e) => drag.start(e, c)}
              onDragEnd={drag.end}
              onDrop={(e) => drag.drop(e, col.id, c)}
              onOpen={() => onOpen(c.id)}
              onMove={(column, before) => drag.move(c, column, before)}
            />
          ))}
        </ul>
      ) : filtering ? (
        <p className="ui-board-empty">{t('boards.noMatches')}</p>
      ) : (
        !adding && (
          <p className="ui-board-empty">
            {all.length === 0 && col.id === 'backlog'
              ? t(canWrite ? 'boards.firstCardWriter' : 'boards.firstCardReader')
              : t('boards.emptyColumn')}
          </p>
        )
      )}
      {canWrite && adding && <AddCard url={url} column={col} onAdded={onAdded} onCancel={() => onAdding(false)} />}
    </section>
  )
}
