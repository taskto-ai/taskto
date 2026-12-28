import { memo, useMemo, useState } from 'react'
import { ChartView, pointText } from '../apps/ChartView'
import { StatTile } from '../apps/StatTile'
import { type Format, type Key, type T, useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { CodeBody, CodeFrame, CopyCode, useLanguageName } from '../ui/CodeBlock'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Skeleton } from '../ui/Skeleton'
import { type Column, Table } from '../ui/Table'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import {
  type ChartReply,
  type ReplyViewData,
  readReplyView,
  type StatsReply,
  type TableReply,
  tooLongForAView,
  type ViewCell,
} from './readReplyView'
import './ReplyView.css'

export const ROWS_AT_FIRST = 20
const DIGITS = { maximumFractionDigits: 10 }
const WRITTEN_AS_A_DATE = /^\d{4}-(?:\d{2}(?:-\d{2})?|W\d{2})$/

const NAMED: Record<ReplyViewData['type'], Key> = {
  chart: 'conversations.replyView.chart',
  stats: 'conversations.replyView.stats',
  table: 'conversations.replyView.table',
}

type View = 'preview' | 'code'

const point = (text: string) => ({ key: WRITTEN_AS_A_DATE.test(text) ? text : '', label: text })

function shown(value: ViewCell, t: T, f: Format): string {
  if (value === null) return '-'
  return typeof value === 'number' ? f.number(value, DIGITS) : pointText(point(value), t, f)
}

function Chart({ chart }: { chart: ChartReply }) {
  const data = useMemo(
    () => ({ x: chart.x.map(point), series: chart.series.map(({ name, values }) => ({ ...point(name), values })) }),
    [chart],
  )
  return <ChartView data={data} variant={chart.variant} stacked={chart.stacked} unit={chart.unit} label={chart.title} />
}

function Stats({ stats }: { stats: StatsReply }) {
  const t = useT()
  const f = useFormat()
  const items = stats.items.map((item, i) => ({ ...item, id: `item-${i}` }))
  return (
    <>
      <p className="ui-reply-view-title">{stats.title}</p>
      <div className="ui-reply-view-stats">
        {items.map(({ id, label, value, unit }) => (
          <StatTile key={id} label={label} value={[shown(value, t, f), unit].filter(Boolean).join(' ')} />
        ))}
      </div>
    </>
  )
}

function Rows({ table }: { table: TableReply }) {
  const t = useT()
  const f = useFormat()
  const [all, setAll] = useState(false)
  const rows = useMemo(() => table.rows.map((cells, i) => ({ id: i, cells })), [table])
  const columns = useMemo(
    () =>
      table.columns.map((header, i): Column<(typeof rows)[number]> => {
        const cells = table.rows.map((row) => row[i])
        const numeric = cells.some((v) => typeof v === 'number') && cells.every((v) => typeof v !== 'string')
        return {
          key: `column-${i}`,
          header,
          numeric,
          rowHeader: i === 0 && cells.every((v) => typeof v === 'string'),
          cell: (row) => shown(row.cells[i], t, f),
        }
      }),
    [table, t, f],
  )
  return (
    <>
      <p className="ui-reply-view-title">{table.title}</p>
      <Table
        caption={table.title}
        columns={columns}
        rows={all ? rows : rows.slice(0, ROWS_AT_FIRST)}
        rowKey={(row) => row.id}
      />
      {rows.length > ROWS_AT_FIRST && (
        <div>
          <Button size="sm" aria-expanded={all} onClick={() => setAll(!all)}>
            {all
              ? t('conversations.replyView.fewerRows')
              : t('conversations.replyView.allRows', { count: rows.length })}
          </Button>
        </div>
      )}
    </>
  )
}

function Drawn({ view }: { view: ReplyViewData }) {
  if (view.type === 'chart') return <Chart chart={view} />
  if (view.type === 'stats') return <Stats stats={view} />
  return <Rows table={view} />
}

export const ReplyView = memo(function ReplyView({
  source,
  state,
}: {
  source: string
  state: 'writing' | 'closed' | 'cut'
}) {
  const t = useT()
  const [side, setSide] = useState<View>('preview')
  const read = useMemo(() => (state === 'closed' ? readReplyView(source) : null), [source, state])
  const waits = state === 'writing' && !tooLongForAView(source)
  const language = useLanguageName('json') ?? 'json'
  const codeName = t('ui.codeBlock.named', { language })
  const label = read ? t(NAMED[read.type], { name: read.title }) : waits ? t('conversations.replyView.waits') : codeName
  return (
    <CodeFrame
      className="ui-reply-view"
      label={label}
      head={
        <>
          {read ? (
            <SegmentedControl
              size="sm"
              label={t('conversations.reply.view')}
              value={side}
              onChange={setSide}
              options={[
                { value: 'preview', label: t('conversations.reply.preview') },
                { value: 'code', label: t('conversations.reply.code') },
              ]}
            />
          ) : (
            <bdi className="ui-code-language">{language}</bdi>
          )}
          <CopyCode code={source} />
        </>
      }
    >
      {waits ? (
        <div className="ui-reply-view-body">
          <Skeleton shape="block" height="12rem" />
          <VisuallyHidden>{t('conversations.replyView.waits')}</VisuallyHidden>
        </div>
      ) : read && side === 'preview' ? (
        <div className="ui-reply-view-body">
          <Drawn view={read} />
        </div>
      ) : (
        <CodeBody code={source} lang="json" settled={state !== 'writing'} label={codeName} />
      )}
    </CodeFrame>
  )
})
