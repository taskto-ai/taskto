import { type FormEvent, useState } from 'react'
import { api, type UsageInvoiceChange, type UsageInvoiceReport, type UsageInvoiceRow, usageInvoicesPath } from '../api'
import { type Format, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { Table } from '../ui/Table'
import { toast } from '../ui/Toast'
import { choosableMonths, currentMonth, isZero, magnitude, windowEndingAt } from './invoiceMonths'
import { decimalMoney } from './money'
import { Alert, FormActions, Loading, Section, useAction } from './parts'
import './ProviderInvoices.css'

const amountPattern = '[0-9]+(\\.[0-9]{1,6})?'

type Draft = { month: string; engine: string; amount: string; fixed: boolean }

function NoPrices({ workspace }: { workspace: number }) {
  const t = useT()
  return (
    <Notice tone="warning" title={t('settings.invoices.noPricesTitle')}>
      {t('settings.invoices.noPricesBody')}{' '}
      <Link href={routePath({ workspace, section: 'admin', item: 'prices' })}>{t('settings.invoices.goToPrices')}</Link>
    </Notice>
  )
}

export function ProviderInvoices({ workspace, noTable }: { workspace: number; noTable: boolean }) {
  const t = useT()
  return (
    <Section title={t('settings.invoices.title')} help={t('settings.invoices.help')}>
      {noTable ? <NoPrices workspace={workspace} /> : <Invoices workspace={workspace} />}
    </Section>
  )
}

function Invoices({ workspace }: { workspace: number }) {
  const t = useT()
  const f = useFormat()
  const months = choosableMonths()
  const [latest, setLatest] = useState(currentMonth())
  const [draft, setDraft] = useState<Draft | null>(null)
  const [confirmDialog, confirm] = useConfirm()
  const removal = useAction()
  const span = windowEndingAt(latest)
  const report = useLoad(
    () => api<UsageInvoiceReport>(`${usageInvoicesPath(workspace)}?from=${span.from}&to=${span.to}`),
    [workspace, span.from, span.to],
  )
  const r = report.data
  const remove = async (row: UsageInvoiceRow) => {
    const yes = await confirm({
      title: t('settings.invoices.removeQuestion', { engine: row.engine, month: f.calendarMonth(row.month) }),
      body: t('settings.invoices.removeBody'),
      confirmLabel: t('settings.invoices.removeConfirm'),
      tone: 'danger',
    })
    if (!yes) return
    const path = `${usageInvoicesPath(workspace)}/${row.month}/${encodeURIComponent(row.engine)}`
    const ok = await removal.run(() => api(path, { method: 'DELETE' }))
    if (ok) {
      toast({ message: t('settings.invoices.removed'), tone: 'success' })
      report.reload()
    }
  }
  return (
    <>
      {confirmDialog}
      <Field label={t('settings.invoices.latest')} hint={t('settings.invoices.latestHelp')}>
        <Select value={latest} onChange={(e) => setLatest(e.target.value)}>
          {months.map((m) => (
            <option key={m} value={m}>
              {f.calendarMonth(m)}
            </option>
          ))}
        </Select>
      </Field>
      <Alert error={report.error} />
      <Alert error={removal.error} code={removal.code} />
      {r === undefined && !report.error && <Loading lines={4} />}
      {r && (
        <>
          <p className="settings-muted">{t('settings.invoices.currencyLine', { currency: r.currency })}</p>
          <Rows report={r} onEdit={(row) => setDraft(draftOf(row))} onRemove={remove} />
          {draft === null && (
            <FormActions>
              <Button onClick={() => setDraft({ month: latest, engine: '', amount: '', fixed: false })}>
                {t('settings.invoices.addAny')}
              </Button>
            </FormActions>
          )}
          {draft !== null && (
            <InvoiceForm
              key={`${draft.month}/${draft.engine}/${draft.fixed}`}
              workspace={workspace}
              currency={r.currency}
              months={months}
              draft={draft}
              onDone={() => {
                setDraft(null)
                report.reload()
              }}
              onCancel={() => setDraft(null)}
            />
          )}
        </>
      )}
    </>
  )
}

function draftOf(row: UsageInvoiceRow): Draft {
  return { month: row.month, engine: row.engine, amount: row.invoice?.amount ?? '', fixed: true }
}

function Rows({
  report,
  onEdit,
  onRemove,
}: {
  report: UsageInvoiceReport
  onEdit: (row: UsageInvoiceRow) => void
  onRemove: (row: UsageInvoiceRow) => void
}) {
  const t = useT()
  const f = useFormat()
  if (report.rows.length === 0) return <p className="settings-muted">{t('settings.invoices.none')}</p>
  return (
    <Table<UsageInvoiceRow>
      caption={t('settings.invoices.caption')}
      rows={report.rows}
      rowKey={(row) => `${row.month}/${row.engine}`}
      columns={[
        {
          key: 'month',
          header: t('settings.invoices.month'),
          rowHeader: true,
          cell: (row) => f.calendarMonth(row.month),
        },
        { key: 'engine', header: t('settings.invoices.engine'), cell: (row) => row.engine },
        { key: 'invoice', header: t('settings.invoices.invoice'), numeric: true, cell: (row) => <Invoice row={row} /> },
        {
          key: 'estimate',
          header: t('settings.invoices.estimate'),
          numeric: true,
          cell: (row) => <Estimate row={row} currency={report.currency} />,
        },
        {
          key: 'difference',
          header: t('settings.invoices.difference'),
          numeric: true,
          cell: (row) => <Difference row={row} currency={report.currency} />,
        },
        {
          key: 'actions',
          header: t('settings.invoices.actions'),
          hiddenHeader: true,
          cell: (row) => (
            <span className="invoices-actions">
              <Button size="sm" onClick={() => onEdit(row)}>
                {row.invoice === null
                  ? t('settings.invoices.add', { engine: row.engine, month: f.calendarMonth(row.month) })
                  : t('settings.invoices.edit', { engine: row.engine, month: f.calendarMonth(row.month) })}
              </Button>
              {row.invoice !== null && (
                <Button size="sm" onClick={() => onRemove(row)}>
                  {t('settings.invoices.remove', { engine: row.engine, month: f.calendarMonth(row.month) })}
                </Button>
              )}
            </span>
          ),
        },
      ]}
    />
  )
}

function Invoice({ row }: { row: UsageInvoiceRow }) {
  const t = useT()
  const f = useFormat()
  if (row.invoice === null) return <span className="invoices-muted">{t('settings.invoices.noInvoice')}</span>
  return (
    <span className="invoices-figure">
      <span>{decimalMoney(f, row.invoice.amount, row.invoice.currency)}</span>
      <span className="invoices-muted">
        {t('settings.invoices.entered', { date: f.dateTime(row.invoice.updated_at) })}
      </span>
    </span>
  )
}

function turnsLine(t: T, key: 'unpricedTurns' | 'unknownTurns', count: number) {
  return t(`settings.invoices.${key}`, { count })
}

function Estimate({ row, currency }: { row: UsageInvoiceRow; currency: string }) {
  const t = useT()
  const f = useFormat()
  const amount = decimalMoney(f, row.estimated_cost, currency)
  return (
    <span className="invoices-figure">
      <span>{row.lower_bound ? t('settings.invoices.atLeast', { amount }) : amount}</span>
      {row.lower_bound && (
        <Badge tone="warning" icon="alert">
          {turnsLine(t, 'unpricedTurns', row.unpriced_turns)}
        </Badge>
      )}
      {row.unknown_funding_turns > 0 && (
        <span className="invoices-muted">{turnsLine(t, 'unknownTurns', row.unknown_funding_turns)}</span>
      )}
    </span>
  )
}

function differenceText(t: T, f: Format, difference: string, currency: string) {
  if (isZero(difference)) return t('settings.invoices.same')
  const amount = decimalMoney(f, magnitude(difference), currency)
  return difference.startsWith('-')
    ? t('settings.invoices.lower', { amount })
    : t('settings.invoices.higher', { amount })
}

function Difference({ row, currency }: { row: UsageInvoiceRow; currency: string }) {
  const t = useT()
  const f = useFormat()
  if (row.currency_mismatch)
    return (
      <Badge tone="warning" icon="alert">
        {t('settings.invoices.mismatch', { currency: row.invoice?.currency ?? '' })}
      </Badge>
    )
  if (row.difference === null) return <span className="invoices-muted">{t('settings.invoices.notCompared')}</span>
  return <span>{differenceText(t, f, row.difference, currency)}</span>
}

function InvoiceForm({
  workspace,
  currency,
  months,
  draft,
  onDone,
  onCancel,
}: {
  workspace: number
  currency: string
  months: string[]
  draft: Draft
  onDone: () => void
  onCancel: () => void
}) {
  const t = useT()
  const f = useFormat()
  const [month, setMonth] = useState(draft.month)
  const [engine, setEngine] = useState(draft.engine)
  const [amount, setAmount] = useState(draft.amount)
  const { busy, error, code, run } = useAction()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const body: UsageInvoiceChange = { amount: amount.trim() }
    const path = `${usageInvoicesPath(workspace)}/${month}/${encodeURIComponent(engine.trim())}`
    const ok = await run(() => api(path, { method: 'PUT', body }))
    if (ok) {
      toast({ message: t('settings.invoices.saved'), tone: 'success' })
      onDone()
    }
  }
  return (
    <Panel plain>
      <form
        className="settings-form invoices-form"
        onSubmit={submit}
        aria-label={
          draft.fixed
            ? t('settings.invoices.formFor', { engine: draft.engine, month: f.calendarMonth(draft.month) })
            : t('settings.invoices.formNew')
        }
      >
        {draft.fixed ? (
          <p className="settings-muted">
            {t('settings.invoices.formFor', { engine: draft.engine, month: f.calendarMonth(draft.month) })}
          </p>
        ) : (
          <>
            <Field label={t('settings.invoices.month')} required>
              <Select value={month} onChange={(e) => setMonth(e.target.value)} disabled={busy}>
                {months.map((m) => (
                  <option key={m} value={m}>
                    {f.calendarMonth(m)}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label={t('settings.invoices.engine')} hint={t('settings.invoices.engineHelp')} required>
              <Input
                value={engine}
                onChange={(e) => setEngine(e.target.value)}
                maxLength={64}
                required
                disabled={busy}
              />
            </Field>
          </>
        )}
        <Field label={t('settings.invoices.amount', { currency })} hint={t('settings.invoices.amountHelp')} required>
          <Input
            value={amount}
            onChange={(e) => setAmount(e.target.value)}
            inputMode="decimal"
            pattern={amountPattern}
            required
            disabled={busy}
          />
        </Field>
        <Alert error={error} code={code} />
        {code === 'usage_invoice_no_prices' && <NoPrices workspace={workspace} />}
        <FormActions>
          <Button type="submit" variant="primary" loading={busy}>
            {t('settings.invoices.save')}
          </Button>
          <Button disabled={busy} onClick={onCancel}>
            {t('settings.invoices.cancel')}
          </Button>
        </FormActions>
      </form>
    </Panel>
  )
}
