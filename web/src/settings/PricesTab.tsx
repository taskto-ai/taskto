import { type FormEvent, useRef, useState } from 'react'
import {
  api,
  type UsageEstimate,
  type UsageEstimatePerson,
  type UsagePrice,
  type UsagePricedGroup,
  type UsagePriceSource,
  type UsagePrices,
  type UsagePricesChange,
  type UsageUnpricedGroup,
  type UsageUnpricedReason,
  usagePricesPath,
} from '../api'
import { type Format, type Key, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Table } from '../ui/Table'
import { toast } from '../ui/Toast'
import { decimalMoney } from './money'
import { ProviderInvoices } from './ProviderInvoices'
import { Alert, FormActions, Loading, Section, SettingsTab, useAction } from './parts'
import './Prices.css'

type Row = {
  key: number
  engine: string
  model: string
  input: string
  output: string
  cacheRead: string
  cacheWrite: string
}

const text = (v: string | null) => v ?? ''
const orNull = (v: string) => (v.trim() === '' ? null : v.trim())

export function PricesTab({ workspace }: { workspace: number }) {
  const t = useT()
  const prices = useLoad(() => api<UsagePrices>(usagePricesPath(workspace)), [workspace])
  const estimate = useLoad(() => api<UsageEstimate>(`${usagePricesPath(workspace)}/estimate`), [workspace])
  const refresh = () => {
    prices.reload()
    estimate.reload()
  }
  return (
    <SettingsTab title={t('settings.tabs.prices')} help={t('settings.prices.intro')}>
      <Alert error={prices.error} />
      {prices.data === undefined && !prices.error && <Loading lines={4} />}
      {prices.data && (
        <PriceForm
          key={prices.data.version}
          workspace={workspace}
          table={prices.data}
          onSaved={refresh}
          reload={prices.reload}
        />
      )}
      <Section title={t('settings.prices.estimate.title')} help={t('settings.prices.estimate.help')}>
        <Alert error={estimate.error} />
        {estimate.data === undefined && !estimate.error && <Loading lines={3} />}
        {estimate.data && <Estimate report={estimate.data} checked={prices.data?.defaults.checked ?? ''} />}
      </Section>
      {prices.data && (
        <ProviderInvoices key={prices.data.version} workspace={workspace} noTable={prices.data.version === 0} />
      )}
    </SettingsTab>
  )
}

function PriceForm({
  workspace,
  table,
  onSaved,
  reload,
}: {
  workspace: number
  table: UsagePrices
  onSaved: () => void
  reload: () => void
}) {
  const t = useT()
  const f = useFormat()
  const seed = table.version === 0 && table.defaults.prices.length > 0 ? table.defaults : null
  const start = seed ? seed.prices : table.prices
  const next = useRef(start.length)
  const today = new Date().toISOString().slice(0, 10)
  const earliest = [today, table.effective_from].sort().at(-1) ?? today
  const [currency, setCurrency] = useState(seed ? seed.currency : table.currency)
  const [effective, setEffective] = useState('')
  const [rows, setRows] = useState<Row[]>(() =>
    start.map((p, key) => ({
      key,
      engine: p.engine,
      model: p.model,
      input: text(p.input),
      output: text(p.output),
      cacheRead: text(p.cache_read),
      cacheWrite: text(p.cache_write),
    })),
  )
  const { busy, error, code, run } = useAction()
  const change = (key: number, field: keyof Omit<Row, 'key'>, value: string) =>
    setRows((all) => all.map((r) => (r.key === key ? { ...r, [field]: value } : r)))
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const prices: UsagePrice[] = rows.map((r) => ({
      engine: r.engine.trim(),
      model: r.model.trim(),
      input: orNull(r.input),
      output: orNull(r.output),
      cache_read: orNull(r.cacheRead),
      cache_write: orNull(r.cacheWrite),
    }))
    const body: UsagePricesChange = {
      version: table.version,
      currency: currency.trim().toUpperCase(),
      effective_from: effective,
      prices,
    }
    let saved: UsagePrices | undefined
    const ok = await run(async () => {
      saved = await api<UsagePrices>(usagePricesPath(workspace), { method: 'PUT', body })
    })
    if (ok && saved) {
      toast({ message: t('settings.prices.saved', { version: saved.version }), tone: 'success' })
      onSaved()
    }
  }
  return (
    <Panel plain>
      <form className="settings-form prices-form" onSubmit={submit}>
        {seed && (
          <Notice tone="warning" title={t('settings.prices.defaultsTitle', { date: f.calendarDate(seed.checked) })}>
            {t('settings.prices.defaultsBody', { date: f.calendarDate(seed.checked) })}
          </Notice>
        )}
        <p className="settings-muted">
          {table.version === 0
            ? seed
              ? null
              : t('settings.prices.noVersion')
            : t('settings.prices.versionLine', { version: table.version, date: f.calendarDate(table.effective_from) })}
        </p>
        <div className="settings-form-row">
          <Field label={t('settings.prices.currency')} hint={t('settings.prices.currencyHelp')} required>
            <Input
              value={currency}
              onChange={(e) => setCurrency(e.target.value.toUpperCase())}
              readOnly={table.version > 0}
              required
              maxLength={3}
              pattern="[A-Za-z]{3}"
              disabled={busy}
            />
          </Field>
          <Field
            label={t('settings.prices.effectiveFrom')}
            hint={
              table.version === 0
                ? t('settings.prices.effectiveHelpFirst')
                : t('settings.prices.effectiveHelp', { date: f.calendarDate(earliest) })
            }
          >
            <Input
              type="date"
              value={effective}
              min={table.version === 0 ? undefined : earliest}
              onChange={(e) => setEffective(e.target.value)}
              disabled={busy}
            />
          </Field>
        </div>
        <p className="settings-muted">{t('settings.prices.perMillion')}</p>
        <ul className="prices-rows" aria-label={t('settings.prices.rowsCaption')}>
          {rows.map((r) => (
            <li key={r.key} className="prices-row">
              <Field label={t('settings.prices.engine')} required>
                <Input
                  value={r.engine}
                  onChange={(e) => change(r.key, 'engine', e.target.value)}
                  required
                  maxLength={64}
                  disabled={busy}
                  dir="auto"
                />
              </Field>
              <Field label={t('settings.prices.model')} required>
                <Input
                  value={r.model}
                  onChange={(e) => change(r.key, 'model', e.target.value)}
                  required
                  maxLength={256}
                  disabled={busy}
                  dir="auto"
                />
              </Field>
              <PriceInput
                label={t('settings.prices.input')}
                value={r.input}
                busy={busy}
                onChange={(v) => change(r.key, 'input', v)}
              />
              <PriceInput
                label={t('settings.prices.output')}
                value={r.output}
                busy={busy}
                onChange={(v) => change(r.key, 'output', v)}
              />
              <PriceInput
                label={t('settings.prices.cacheRead')}
                value={r.cacheRead}
                busy={busy}
                onChange={(v) => change(r.key, 'cacheRead', v)}
              />
              <PriceInput
                label={t('settings.prices.cacheWrite')}
                value={r.cacheWrite}
                busy={busy}
                onChange={(v) => change(r.key, 'cacheWrite', v)}
              />
              <Button disabled={busy} onClick={() => setRows((all) => all.filter((x) => x.key !== r.key))}>
                {t('settings.prices.removeRow')}
              </Button>
            </li>
          ))}
        </ul>
        <Alert error={error} code={code} />
        <FormActions>
          <Button
            disabled={busy}
            onClick={() =>
              setRows((all) => [
                ...all,
                { key: next.current++, engine: '', model: '', input: '', output: '', cacheRead: '', cacheWrite: '' },
              ])
            }
          >
            {t('settings.prices.addRow')}
          </Button>
          <Button type="submit" variant="primary" loading={busy}>
            {seed ? t('settings.prices.saveDefaults') : t('settings.prices.save')}
          </Button>
          {code === 'usage_prices_changed' && <Button onClick={reload}>{t('settings.prices.reloadLatest')}</Button>}
        </FormActions>
      </form>
    </Panel>
  )
}

function PriceInput({
  label,
  value,
  busy,
  onChange,
}: {
  label: string
  value: string
  busy: boolean
  onChange: (v: string) => void
}) {
  return (
    <Field label={label}>
      <Input
        value={value}
        onChange={(e) => onChange(e.target.value)}
        inputMode="decimal"
        pattern="[0-9]+(\.[0-9]{1,6})?"
        disabled={busy}
      />
    </Field>
  )
}

const reasonKey = (r: UsageUnpricedReason) => `settings.prices.estimate.reasons.${r}` as Key

const sourceKey = (s: UsagePriceSource) => `settings.prices.estimate.sources.${s}` as Key

const amount = (f: Format, cost: string, currency: string, priced: number, missing: string) =>
  priced > 0 && currency ? decimalMoney(f, cost, currency) : missing

function Estimate({ report, checked }: { report: UsageEstimate; checked: string }) {
  const t = useT()
  const f = useFormat()
  const missing = t('settings.prices.estimate.notAvailable')
  if (report.people.length === 0) return <p className="settings-muted">{t('settings.prices.estimate.none')}</p>
  return (
    <>
      {!report.currency && <Notice tone="info">{t('settings.prices.estimate.noPrices')}</Notice>}
      {report.default_rows > 0 && (
        <Notice tone="warning">
          {t('settings.prices.estimate.defaultsUsed', { count: report.default_rows, date: f.calendarDate(checked) })}
        </Notice>
      )}
      <Table<UsageEstimatePerson>
        caption={t('settings.prices.estimate.caption')}
        rows={report.people}
        rowKey={(p) => `${p.month}:${p.user_id ?? 'workspace'}`}
        columns={[
          { key: 'month', header: t('settings.prices.estimate.month'), cell: (p) => f.calendarMonth(p.month) },
          {
            key: 'person',
            header: t('settings.prices.estimate.person'),
            rowHeader: true,
            cell: (p) => person(t, p),
          },
          {
            key: 'cost',
            header: t('settings.prices.estimate.cost'),
            numeric: true,
            cell: (p) => amount(f, p.estimated_cost, report.currency, p.priced_rows, missing),
          },
          {
            key: 'rows',
            header: t('settings.prices.estimate.unpricedRows'),
            numeric: true,
            cell: (p) => f.number(p.unpriced_rows),
          },
          {
            key: 'turns',
            header: t('settings.prices.estimate.unpricedTurns'),
            numeric: true,
            cell: (p) => f.number(p.unpriced_turns),
          },
        ]}
      />
      <p>
        {t('settings.prices.estimate.total', {
          amount: amount(f, report.estimated_cost, report.currency, report.priced_rows, missing),
        })}
      </p>
      {report.priced.length > 0 && <Priced groups={report.priced} currency={report.currency} />}
      {report.unpriced.length > 0 && <Unpriced groups={report.unpriced} />}
    </>
  )
}

function person(t: T, p: UsageEstimatePerson): string {
  if (p.user_id === null) return t('settings.prices.estimate.workspace')
  return p.member ? p.name : t('settings.prices.estimate.former')
}

function Priced({ groups, currency }: { groups: UsagePricedGroup[]; currency: string }) {
  const t = useT()
  const f = useFormat()
  return (
    <Section
      title={t('settings.prices.estimate.pricedTitle')}
      help={t('settings.prices.estimate.pricedHelp')}
      level={3}
    >
      <Table<UsagePricedGroup>
        caption={t('settings.prices.estimate.pricedCaption')}
        rows={groups}
        rowKey={(g) => `${g.engine}:${g.model}:${g.price_source}`}
        columns={[
          { key: 'engine', header: t('settings.prices.engine'), cell: (g) => g.engine },
          { key: 'model', header: t('settings.prices.model'), cell: (g) => g.model },
          {
            key: 'source',
            header: t('settings.prices.estimate.priceSource'),
            cell: (g) => t(sourceKey(g.price_source)),
          },
          { key: 'rows', header: t('settings.prices.estimate.rows'), numeric: true, cell: (g) => f.number(g.rows) },
          {
            key: 'cost',
            header: t('settings.prices.estimate.cost'),
            numeric: true,
            cell: (g) => decimalMoney(f, g.estimated_cost, currency),
          },
        ]}
      />
    </Section>
  )
}

function Unpriced({ groups }: { groups: UsageUnpricedGroup[] }) {
  const t = useT()
  const f = useFormat()
  return (
    <Section
      title={t('settings.prices.estimate.unpricedTitle')}
      help={t('settings.prices.estimate.unpricedHelp')}
      level={3}
    >
      <Table<UsageUnpricedGroup>
        caption={t('settings.prices.estimate.unpricedCaption')}
        rows={groups}
        rowKey={(g) => `${g.engine}:${g.model ?? ''}:${g.reason}`}
        columns={[
          { key: 'engine', header: t('settings.prices.engine'), cell: (g) => g.engine },
          {
            key: 'model',
            header: t('settings.prices.model'),
            cell: (g) => g.model ?? t('settings.prices.estimate.noModel'),
          },
          { key: 'reason', header: t('settings.prices.estimate.reason'), cell: (g) => t(reasonKey(g.reason)) },
          { key: 'rows', header: t('settings.prices.estimate.rows'), numeric: true, cell: (g) => f.number(g.rows) },
          { key: 'turns', header: t('settings.prices.estimate.turns'), numeric: true, cell: (g) => f.number(g.turns) },
        ]}
      />
    </Section>
  )
}
