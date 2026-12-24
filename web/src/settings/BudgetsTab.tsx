import { type FormEvent, useState } from 'react'
import {
  api,
  type BudgetChange,
  type BudgetMine,
  type BudgetOverview,
  type BudgetPerson,
  budgetsPath,
  type UsagePrices,
  usagePricesPath,
} from '../api'
import { type Format, type Key, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Meter } from '../ui/Meter'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Table } from '../ui/Table'
import { toast } from '../ui/Toast'
import './Budgets.css'
import { BudgetGroups } from './BudgetGroups'
import { NoPrices, NoPricesAfterRefusal } from './BudgetNoPrices'
import { decimalMoney, reaches, share } from './money'
import { Alert, Facts, FormActions, Loading, Section, SettingsTab, useAction } from './parts'

const amountPattern = '[0-9]+(\\.[0-9]{1,6})?'

export function BudgetsTab({
  workspace,
  admin,
  scope,
}: {
  workspace: number
  admin: boolean
  scope: 'mine' | 'workspace'
}) {
  const t = useT()
  const shared = admin && scope === 'workspace'
  return (
    <SettingsTab
      title={t('settings.tabs.budgets')}
      help={shared ? t('settings.budgets.adminIntro') : t('settings.budgets.mineIntro')}
    >
      {shared ? <AdminBudgets workspace={workspace} /> : <MyBudget workspace={workspace} />}
    </SettingsTab>
  )
}

function usePercent() {
  const f = useFormat()
  return (ratio: number) => f.number(ratio, { style: 'percent', maximumFractionDigits: 0 })
}

function Resets({ month, resets }: { month: string; resets: string }) {
  const t = useT()
  const f = useFormat()
  return (
    <p className="settings-muted">
      {t('settings.budgets.monthLine', { month: f.calendarMonth(month), date: f.calendarDate(resets) })}
    </p>
  )
}

function Usage({ spent, cap, label }: { spent: string; cap: string | null; label: string }) {
  const t = useT()
  const percent = usePercent()
  if (cap === null) return <span className="budgets-muted">{t('settings.budgets.noMeter')}</span>
  const ratio = share(spent, cap)
  return (
    <span className="budgets-usage">
      <Meter value={Math.min(ratio, 1)} max={1} label={label} warnAt={0.8} dangerAt={1} />
      <span className="budgets-percent">{percent(ratio)}</span>
    </span>
  )
}

function unpricedLine(t: T, count: number) {
  return t('settings.budgets.unpricedTurns', { count })
}

function mineSource(source: string): string {
  return source === 'person' || source === 'group' || source === 'default' ? source : 'default'
}

function MyBudget({ workspace }: { workspace: number }) {
  const t = useT()
  const f = useFormat()
  const mine = useLoad(() => api<BudgetMine>(`${budgetsPath(workspace)}/me`), [workspace])
  const m = mine.data
  return (
    <>
      <Alert error={mine.error} />
      {m === undefined && !mine.error && <Loading lines={3} />}
      {m && (
        <>
          <Panel plain className="settings-panel-body">
            <Facts
              items={[
                {
                  key: 'limit',
                  term: t('settings.budgets.limit'),
                  value: m.cap === null ? t('settings.budgets.none') : decimalMoney(f, m.cap, m.currency),
                },
                { key: 'spent', term: t('settings.budgets.spent'), value: decimalMoney(f, m.spent, m.currency) },
                ...(m.cap === null
                  ? []
                  : [
                      {
                        key: 'source',
                        term: t('settings.budgets.source'),
                        value: t(`settings.budgets.sourcesMine.${mineSource(m.cap_source)}` as Key),
                      },
                    ]),
                ...(m.remaining === null
                  ? []
                  : [
                      {
                        key: 'left',
                        term: t('settings.budgets.remaining'),
                        value: decimalMoney(f, m.remaining, m.currency),
                      },
                    ]),
              ]}
            />
            <Usage spent={m.spent} cap={m.cap} label={t('settings.budgets.meterMine')} />
          </Panel>
          {m.cap !== null && reaches(m.spent, m.cap) && (
            <Notice tone="warning">{t('settings.budgets.reachedMine')}</Notice>
          )}
          {m.cap === null && <p className="settings-muted">{t('settings.budgets.noLimitMine')}</p>}
          {m.unpriced_turns > 0 && <Notice tone="info">{unpricedLine(t, m.unpriced_turns)}</Notice>}
          <Resets month={m.month} resets={m.resets} />
          <p className="settings-muted">{t('settings.budgets.scopeMine')}</p>
        </>
      )}
    </>
  )
}

function AdminBudgets({ workspace }: { workspace: number }) {
  const t = useT()
  const overview = useLoad(() => api<BudgetOverview>(budgetsPath(workspace)), [workspace])
  const prices = useLoad(() => api<UsagePrices>(usagePricesPath(workspace)), [workspace])
  const [editing, setEditing] = useState<number | null>(null)
  const o = overview.data
  const noTable = prices.data !== undefined && prices.data.version === 0
  return (
    <>
      <Alert error={overview.error} />
      {o === undefined && !overview.error && <Loading lines={5} />}
      {noTable && <NoPrices workspace={workspace} />}
      {o && (
        <>
          <p className="settings-muted">{t('settings.budgets.currencyLine', { currency: o.currency })}</p>
          <Resets month={o.month} resets={o.resets} />
          <p className="settings-muted">{t('settings.budgets.scopeAdmin')}</p>
          <DefaultForm workspace={workspace} overview={o} noTable={noTable} onSaved={overview.reload} />
          <BudgetGroups workspace={workspace} noTable={noTable} onChanged={overview.reload} />
          <Section title={t('settings.budgets.people')} help={t('settings.budgets.peopleHelp')}>
            {o.truncated && <Notice tone="warning">{t('settings.budgets.truncated')}</Notice>}
            <People overview={o} editing={editing} onEdit={setEditing} />
            {editing !== null && o.people.some((p) => p.user_id === editing) && (
              <PersonForm
                key={editing}
                workspace={workspace}
                overview={o}
                noTable={noTable}
                person={o.people.find((p) => p.user_id === editing) as BudgetPerson}
                onDone={() => {
                  setEditing(null)
                  overview.reload()
                }}
                onCancel={() => setEditing(null)}
              />
            )}
          </Section>
        </>
      )}
    </>
  )
}

function limitText(t: T, f: Format, o: BudgetOverview, p: BudgetPerson): string {
  if (p.unlimited) return t('settings.budgets.noLimit')
  if (p.cap !== null) return decimalMoney(f, p.cap, o.currency)
  if (p.effective_cap !== null && p.cap_source === 'group') return decimalMoney(f, p.effective_cap, o.currency)
  if (p.effective_cap !== null)
    return t('settings.budgets.fromDefault', { amount: decimalMoney(f, p.effective_cap, o.currency) })
  return t('settings.budgets.none')
}

const SOURCES = ['person', 'group', 'default', 'none', 'unlimited']

function sourceText(t: T, p: BudgetPerson): string {
  if (p.cap_source === 'group' && p.cap_group) return t('settings.budgets.sourceGroup', { name: p.cap_group.name })
  const known = SOURCES.includes(p.cap_source) ? p.cap_source : 'none'
  return t(`settings.budgets.sources.${known}` as Key)
}

function People({
  overview,
  editing,
  onEdit,
}: {
  overview: BudgetOverview
  editing: number | null
  onEdit: (id: number) => void
}) {
  const t = useT()
  const f = useFormat()
  if (overview.people.length === 0) return <p className="settings-muted">{t('settings.budgets.noPeople')}</p>
  return (
    <Table<BudgetPerson>
      caption={t('settings.budgets.caption')}
      rows={overview.people}
      rowKey={(p) => p.user_id}
      columns={[
        { key: 'person', header: t('settings.budgets.person'), rowHeader: true, cell: (p) => p.name },
        { key: 'limit', header: t('settings.budgets.limit'), numeric: true, cell: (p) => limitText(t, f, overview, p) },
        { key: 'source', header: t('settings.budgets.source'), cell: (p) => sourceText(t, p) },
        {
          key: 'spent',
          header: t('settings.budgets.spent'),
          numeric: true,
          cell: (p) => decimalMoney(f, p.spent, overview.currency),
        },
        {
          key: 'use',
          header: t('settings.budgets.use'),
          cell: (p) => (
            <Usage spent={p.spent} cap={p.effective_cap} label={t('settings.budgets.meterPerson', { name: p.name })} />
          ),
        },
        {
          key: 'unpriced',
          header: t('settings.budgets.unpriced'),
          numeric: true,
          cell: (p) =>
            p.unpriced_turns > 0 ? (
              <Badge tone="warning" icon="alert">
                {unpricedLine(t, p.unpriced_turns)}
              </Badge>
            ) : (
              f.number(0)
            ),
        },
        {
          key: 'change',
          header: t('settings.budgets.actions'),
          hiddenHeader: true,
          cell: (p) => (
            <Button size="sm" aria-pressed={editing === p.user_id} onClick={() => onEdit(p.user_id)}>
              {t('settings.budgets.change', { name: p.name })}
            </Button>
          ),
        },
      ]}
    />
  )
}

function DefaultForm({
  workspace,
  overview,
  noTable,
  onSaved,
}: {
  workspace: number
  overview: BudgetOverview
  noTable: boolean
  onSaved: () => void
}) {
  const t = useT()
  const f = useFormat()
  const [amount, setAmount] = useState(overview.default ?? '')
  const { busy, error, code, run } = useAction()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const body: BudgetChange = { amount: amount.trim() }
    const ok = await run(() => api(`${budgetsPath(workspace)}/default`, { method: 'PUT', body }))
    if (ok) {
      toast({ message: t('settings.budgets.savedDefault'), tone: 'success' })
      onSaved()
    }
  }
  const clear = async () => {
    const ok = await run(() => api(`${budgetsPath(workspace)}/default`, { method: 'DELETE' }))
    if (ok) {
      setAmount('')
      toast({ message: t('settings.budgets.clearedDefault'), tone: 'success' })
      onSaved()
    }
  }
  return (
    <Section title={t('settings.budgets.defaultTitle')} help={t('settings.budgets.defaultHelp')}>
      <Panel plain>
        <form className="settings-form budgets-form" onSubmit={submit}>
          <p className="settings-muted">
            {overview.default === null
              ? t('settings.budgets.defaultNone')
              : t('settings.budgets.defaultNow', { amount: decimalMoney(f, overview.default, overview.currency) })}
          </p>
          <Field
            label={t('settings.budgets.amount', { currency: overview.currency })}
            hint={t('settings.budgets.amountHelp')}
            required
          >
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
          <NoPricesAfterRefusal code={code} noTable={noTable} workspace={workspace} />
          <FormActions>
            <Button type="submit" variant="primary" loading={busy}>
              {t('settings.budgets.saveDefault')}
            </Button>
            {overview.default !== null && (
              <Button disabled={busy} onClick={clear}>
                {t('settings.budgets.clearDefault')}
              </Button>
            )}
          </FormActions>
        </form>
      </Panel>
    </Section>
  )
}

type Mode = 'default' | 'own' | 'none'

function modeOf(p: BudgetPerson): Mode {
  if (p.unlimited) return 'none'
  return p.cap !== null ? 'own' : 'default'
}

function PersonForm({
  workspace,
  overview,
  noTable,
  person,
  onDone,
  onCancel,
}: {
  workspace: number
  overview: BudgetOverview
  noTable: boolean
  person: BudgetPerson
  onDone: () => void
  onCancel: () => void
}) {
  const t = useT()
  const [mode, setMode] = useState<Mode>(modeOf(person))
  const [amount, setAmount] = useState(person.cap ?? '')
  const { busy, error, code, run } = useAction()
  const path = `${budgetsPath(workspace)}/people/${person.user_id}`
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const ok = await run(() => {
      if (mode === 'default') return api(path, { method: 'DELETE' })
      const body: BudgetChange = mode === 'none' ? { unlimited: true } : { amount: amount.trim() }
      return api(path, { method: 'PUT', body })
    })
    if (ok) {
      toast({ message: t('settings.budgets.savedPerson', { name: person.name }), tone: 'success' })
      onDone()
    }
  }
  return (
    <Panel plain>
      <form
        className="settings-form budgets-form"
        onSubmit={submit}
        aria-label={t('settings.budgets.formFor', { name: person.name })}
      >
        <SegmentedControl<Mode>
          label={t('settings.budgets.modeLabel', { name: person.name })}
          value={mode}
          onChange={setMode}
          disabled={busy}
          options={[
            { value: 'default', label: t('settings.budgets.modeDefault') },
            { value: 'own', label: t('settings.budgets.modeOwn') },
            { value: 'none', label: t('settings.budgets.modeNone') },
          ]}
        />
        <p className="settings-muted">{t(`settings.budgets.modeHelp.${mode}`)}</p>
        {mode === 'own' && (
          <Field
            label={t('settings.budgets.amount', { currency: overview.currency })}
            hint={t('settings.budgets.amountHelp')}
            required
          >
            <Input
              value={amount}
              onChange={(e) => setAmount(e.target.value)}
              inputMode="decimal"
              pattern={amountPattern}
              required
              disabled={busy}
            />
          </Field>
        )}
        <Alert error={error} code={code} />
        <NoPricesAfterRefusal code={code} noTable={noTable} workspace={workspace} />
        <FormActions>
          <Button type="submit" variant="primary" loading={busy}>
            {t('settings.budgets.save')}
          </Button>
          <Button disabled={busy} onClick={onCancel}>
            {t('settings.budgets.cancel')}
          </Button>
        </FormActions>
      </form>
    </Panel>
  )
}
