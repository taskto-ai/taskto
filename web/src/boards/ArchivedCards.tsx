import type { Card } from '../api'
import { useFormat, useT } from '../i18n'
import type { Loaded } from '../load'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { COLUMN_LABELS } from './columns'

export function ArchivedCards({
  cards,
  open,
  onOpen,
}: {
  cards: Loaded<Card[]>
  open: number | null
  onOpen: (id: number) => void
}) {
  const t = useT()
  const f = useFormat()
  const name = t('boards.archivedCards')
  return (
    <section className="ui-board-column" aria-label={name}>
      <div className="ui-board-column-head">
        <Heading level={2} size="subsection" className="ui-board-column-name">
          {name}
          {cards.data && <span className="ui-board-count">{f.number(cards.data.length)}</span>}
        </Heading>
      </div>
      <p className="ui-board-hint">{t('boards.archivedCardsHelp')}</p>
      {cards.error && (
        <Notice
          tone="danger"
          action={
            <Button size="sm" onClick={cards.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {cards.error}
        </Notice>
      )}
      {!cards.data && !cards.error && <Skeleton shape="block" height="48px" />}
      {cards.data?.length === 0 && <p className="ui-board-empty">{t('boards.noArchivedCards')}</p>}
      {cards.data && cards.data.length > 0 && (
        <ul className="ui-board-cards">
          {cards.data.map((c) => (
            <li key={c.id} className="ui-board-card" data-current={open === c.id || undefined}>
              <Button
                variant="ghost"
                className="ui-board-card-open"
                data-card-open={c.id}
                aria-current={open === c.id || undefined}
                onClick={() => onOpen(c.id)}
              >
                <span className="ui-board-card-title">{c.title}</span>
                {c.archived_from && (
                  <span className="ui-board-card-meta">
                    {t('boards.archivedFrom', { column: t(COLUMN_LABELS[c.archived_from]) })}
                  </span>
                )}
              </Button>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
