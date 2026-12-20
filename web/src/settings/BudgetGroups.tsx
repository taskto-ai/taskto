import { type FormEvent, useState } from 'react'
import { ApiError, api, type BudgetGroupCap, type BudgetGroupCaps, budgetsPath, errorText } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Table } from '../ui/Table'
import { toast } from '../ui/Toast'
import { NoPricesAfterRefusal } from './BudgetNoPrices'
import { decimalMoney } from './money'
import { Alert, FormActions, Loading, Section, useAction } from './parts'

const amountPattern = '[0-9]+(\\.[0-9]{1,6})?'

export function BudgetGroups({
  workspace,
  noTable,
  onChanged,
}: {
  workspace: number
  noTable: boolean
  onChanged: () => void
}) {
  const t = useT()
  const f = useFormat()
  const path = `${budgetsPath(workspace)}/groups`
  const groups = useLoad(() => api<BudgetGroupCaps>(path), [path])
  const [editing, setEditing] = useState<number | null>(null)
  const [gone, setGone] = useState<string | null>(null)
  const list = groups.data
  const current = list?.groups.find((g) => g.id === editing)
  const vanished = (message: string) => {
    setEditing(null)
    setGone(message)
    groups.reload()
  }
  return (
    <Section title={t('settings.budgets.groups.title')} help={t('settings.budgets.groups.help')}>
      <Alert error={groups.error} />
      {gone && <Notice tone="warning">{gone}</Notice>}
      {list === undefined && !groups.error && <Loading lines={3} />}
      {list?.groups.length === 0 && (
        <EmptyState title={t('settings.budgets.groups.none')}>
          {t('settings.budgets.groups.noneHelp')}{' '}
          <Link href={routePath({ workspace, section: 'admin', item: 'members' })}>
            {t('settings.budgets.groups.goToMembers')}
          </Link>
        </EmptyState>
      )}
      {list && list.groups.length > 0 && (
        <Table<BudgetGroupCap>
          caption={t('settings.budgets.groups.caption')}
          rows={list.groups}
          rowKey={(g) => g.id}
          columns={[
            { key: 'group', header: t('settings.budgets.groups.group'), rowHeader: true, cell: (g) => g.name },
            {
              key: 'members',
              header: t('settings.budgets.groups.members'),
              numeric: true,
              cell: (g) => f.number(g.members),
            },
            {
              key: 'cap',
              header: t('settings.budgets.groups.cap'),
              numeric: true,
              cell: (g) => (g.cap === null ? t('settings.budgets.none') : decimalMoney(f, g.cap, list.currency)),
            },
            {
              key: 'change',
              header: t('settings.budgets.actions'),
              hiddenHeader: true,
              cell: (g) => (
                <Button size="sm" aria-pressed={editing === g.id} onClick={() => setEditing(g.id)}>
                  {t('settings.budgets.groups.change', { name: g.name })}
                </Button>
              ),
            },
          ]}
        />
      )}
      {list && current && (
        <GroupCapForm
          key={`${current.id}-${current.cap ?? ''}`}
          path={path}
          workspace={workspace}
          group={current}
          currency={list.currency}
          noTable={noTable}
          onGone={vanished}
          onDone={() => {
            setEditing(null)
            setGone(null)
            groups.reload()
            onChanged()
          }}
          onCancel={() => setEditing(null)}
        />
      )}
    </Section>
  )
}

function GroupCapForm({
  path,
  workspace,
  group,
  currency,
  noTable,
  onGone,
  onDone,
  onCancel,
}: {
  path: string
  workspace: number
  group: BudgetGroupCap
  currency: string
  noTable: boolean
  onGone: (message: string) => void
  onDone: () => void
  onCancel: () => void
}) {
  const t = useT()
  const [amount, setAmount] = useState(group.cap ?? '')
  const { busy, error, code, run } = useAction()
  const send = async (request: () => Promise<unknown>, saved: string) => {
    const ok = await run(async () => {
      try {
        await request()
      } catch (err) {
        if (err instanceof ApiError && err.code === 'scim_group_not_found') {
          onGone(errorText(err))
          return
        }
        throw err
      }
      toast({ message: saved, tone: 'success' })
      onDone()
    })
    return ok
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    return send(
      () => api(`${path}/${group.id}`, { method: 'PUT', body: { amount: amount.trim() } }),
      t('settings.budgets.groups.saved', { name: group.name }),
    )
  }
  const clear = () =>
    send(
      () => api(`${path}/${group.id}`, { method: 'DELETE' }),
      t('settings.budgets.groups.cleared', { name: group.name }),
    )
  return (
    <Panel plain>
      <form
        className="settings-form budgets-form"
        onSubmit={submit}
        aria-label={t('settings.budgets.groups.formFor', { name: group.name })}
      >
        <p className="settings-muted">{t('settings.budgets.groups.formHelp', { name: group.name })}</p>
        <Field label={t('settings.budgets.amount', { currency })} hint={t('settings.budgets.amountHelp')} required>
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
            {t('settings.budgets.save')}
          </Button>
          {group.cap !== null && (
            <Button disabled={busy} onClick={clear}>
              {t('settings.budgets.groups.clear')}
            </Button>
          )}
          <Button disabled={busy} onClick={onCancel}>
            {t('settings.budgets.cancel')}
          </Button>
        </FormActions>
      </form>
    </Panel>
  )
}
