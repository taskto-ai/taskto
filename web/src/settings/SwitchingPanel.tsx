import {
  api,
  CLI_PRODUCTS,
  CLI_SWITCHING,
  type CliSwitching,
  type QueueAccount,
  type QueueCli,
  type QueueModel,
  type SharedCliName,
  ws,
} from '../api'
import { CliWindows, useUsageRefresh } from '../CliWindows'
import type { ModelProvider } from '../conversations/ModelPicker'
import { onComputer } from '../conversations/modelReadiness'
import { type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Field } from '../ui/Field'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { AgentMark } from '../ui/providerMarks/ProviderMark'
import { Select } from '../ui/Select'
import { Switch } from '../ui/Switch'
import { CLI_TERMS } from './CliAccountsTab'
import { Alert, Loading, Section, useAction } from './parts'
import { SHARED_TERMS } from './SharedCliAccounts'

const entry = (a: QueueAccount) => {
  if (a.kind === 'model') return { provider: a.id, model_id: a.model_id }
  return a.kind === 'own' ? { account: a.id } : { shared: Number(a.id) }
}
const key = (a: QueueAccount) =>
  a.kind === 'model' ? `model:${JSON.stringify([a.id, a.model_id])}` : `${a.kind}:${a.id}`

function modelEntries(providers: ModelProvider[]): QueueModel[] {
  return providers
    .filter((p) => p.scope !== 'cli' && !onComputer(p))
    .flatMap((p) =>
      p.models.map((m) => ({
        kind: 'model' as const,
        id: p.provider,
        cli: '' as const,
        model_id: m.id,
        title: m.name || m.id,
        limited: false,
      })),
    )
}

function accountTitle(t: T, a: QueueCli): string {
  const name = CLI_PRODUCTS[a.cli] ?? a.cli
  if (a.kind === 'shared') {
    return a.label && a.workspace_name
      ? t('settings.switching.shared', { name, label: a.label, workspace: a.workspace_name })
      : a.title
  }
  if (a.label) return t('settings.switching.ownLabelled', { name, label: a.label })
  if (a.number === undefined) return a.title
  return a.number > 1 ? t('settings.switching.ownNumbered', { name, number: a.number }) : name
}

function modelTitle(t: T, a: QueueModel, level: number, models: QueueModel[], providers: ModelProvider[]): string {
  const title = models.find((m) => key(m) === key(a))?.title ?? a.model_id
  const provider = providers.find((p) => p.provider === a.id)?.name || a.id
  if (level === 0) return t('settings.switching.model', { name: title, provider })
  if (level === 1) return t('settings.switching.model', { name: title, provider: `${provider}, ${a.id}` })
  return t('settings.switching.model', {
    name: JSON.stringify([title, a.model_id]),
    provider: JSON.stringify([provider, a.id]),
  })
}

const LAST_LEVEL = 2

function titlesOf(
  t: T,
  entries: QueueAccount[],
  models: QueueModel[],
  providers: ModelProvider[],
): Map<string, string> {
  const levels = new Map<string, number>()
  const titleOf = (a: QueueAccount) =>
    a.kind === 'model' ? modelTitle(t, a, levels.get(key(a)) ?? 0, models, providers) : accountTitle(t, a)
  for (let round = 0; round <= LAST_LEVEL; round++) {
    const byTitle = new Map<string, Map<string, QueueAccount>>()
    for (const a of entries) {
      const title = titleOf(a)
      byTitle.set(title, (byTitle.get(title) ?? new Map()).set(key(a), a))
    }
    let changed = false
    for (const same of byTitle.values()) {
      if (same.size < 2) continue
      for (const a of same.values()) {
        const level = levels.get(key(a)) ?? 0
        if (a.kind !== 'model' || level >= LAST_LEVEL) continue
        levels.set(key(a), level + 1)
        changed = true
      }
    }
    if (!changed) break
  }
  return new Map(entries.map((a) => [key(a), titleOf(a)]))
}

export function SwitchingPanel({ workspace }: { workspace?: number }) {
  const state = useLoad(() => api<CliSwitching>(CLI_SWITCHING), [])
  useUsageRefresh(state)
  const providers = useLoad(
    () =>
      workspace === undefined
        ? Promise.resolve<ModelProvider[]>([])
        : api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`).then((r) => r.providers),
    [workspace],
  )
  const action = useAction()
  const t = useT()
  const f = useFormat()
  const save = (body: { enabled?: boolean; wait_for_limit?: boolean; queue?: QueueAccount[] }) =>
    action
      .run(() =>
        api(CLI_SWITCHING, {
          method: 'PUT',
          body: { ...body, ...(body.queue ? { queue: body.queue.map(entry) } : {}) },
        }),
      )
      .then(() => state.reload())
  if (!state.data || state.error) {
    return (
      <Section title={t('settings.switching.title')}>
        <Alert error={state.error} />
        {!state.error && <Loading lines={2} />}
      </Section>
    )
  }
  const { enabled, queue, available } = state.data
  const queued = new Set(queue.map(key))
  const models = modelEntries(providers.data ?? [])
  const rest: QueueAccount[] = [...available, ...models].filter((a) => !queued.has(key(a)))
  const titles = titlesOf(t, [...queue, ...rest], models, providers.data ?? [])
  const titleOf = (a: QueueAccount) => titles.get(key(a)) ?? a.title
  const move = (i: number, by: number) => {
    const next = [...queue]
    const [a] = next.splice(i, 1)
    next.splice(i + by, 0, a)
    save({ queue: next })
  }
  const clis = [...new Set(available.map((a) => a.cli))].filter((cli): cli is SharedCliName => cli !== 'opencode')
  return (
    <Section title={t('settings.switching.title')}>
      <p className="settings-muted">{t('settings.switching.intro')}</p>
      <p className="settings-muted">{t('settings.switching.behaviour')}</p>
      <p className="settings-muted">{t('settings.switching.fallback')}</p>
      <Panel plain className="settings-panel-body">
        <Switch
          label={t('settings.switching.wait')}
          checked={state.data.wait_for_limit ?? false}
          disabled={action.busy}
          onChange={(e) => save({ wait_for_limit: e.target.checked })}
        />
        <p className="settings-muted">{t('settings.switching.waitHint')}</p>
        <Switch
          label={t('settings.switching.toggle')}
          checked={enabled}
          disabled={action.busy}
          onChange={(e) => save({ enabled: e.target.checked })}
        />
        <Notice tone="warning">
          {t('settings.switching.warning')}
          {clis.length > 0 && (
            <ul className="settings-terms" aria-label={t('settings.switching.termsLabel')}>
              {clis.map((cli) => (
                <li key={cli}>
                  <Details
                    items={[
                      <a key="terms" href={CLI_TERMS[cli]} target="_blank" rel="noopener noreferrer">
                        {t('settings.actions.termsOf', { name: CLI_PRODUCTS[cli] })}
                      </a>,
                      ...(available.some((a) => a.cli === cli && a.kind === 'shared')
                        ? SHARED_TERMS[cli].map((term) => (
                            <a key={term.href} href={term.href} target="_blank" rel="noopener noreferrer">
                              {t(term.label)}
                            </a>
                          ))
                        : []),
                    ]}
                  />
                </li>
              ))}
            </ul>
          )}
        </Notice>
      </Panel>
      <Alert error={action.error} />
      {providers.error && (
        <Notice tone="danger">
          {t('settings.switching.modelsFailed', { error: providers.error })}{' '}
          <Button size="sm" variant="ghost" onClick={() => providers.reload()}>
            {t('app.tryAgain')}
          </Button>
        </Notice>
      )}
      {queue.length === 0 ? (
        <p className="settings-muted">
          {t(rest.length > 0 ? 'settings.switching.emptyAvailable' : 'settings.switching.empty')}
        </p>
      ) : (
        <Panel>
          <ol className="settings-queue" aria-label={t('settings.switching.queue')}>
            {queue.map((a, i) => {
              const title = titleOf(a)
              return (
                <li key={key(a)} className="settings-queue-item" aria-label={title}>
                  <span className="settings-person-text">
                    <span className="settings-person-name">
                      <AgentMark cli={a.cli} />
                      {t('settings.switching.position', { position: i + 1, name: title })}
                      {a.limited && <Badge tone="warning">{t('settings.switching.limitedBadge')}</Badge>}
                    </span>
                    {a.kind === 'own' && <CliWindows account={a} />}
                    {a.limited && (
                      <span className="settings-muted">
                        {a.limited_until
                          ? t('settings.switching.atLimitUntil', { time: f.dateTime(a.limited_until) })
                          : t('settings.switching.atLimit')}
                      </span>
                    )}
                  </span>
                  <span className="settings-actions">
                    <IconButton
                      size="sm"
                      icon="up"
                      label={t('settings.switching.moveUp', { name: title })}
                      disabled={action.busy || i === 0}
                      onClick={() => move(i, -1)}
                    />
                    <IconButton
                      size="sm"
                      icon="down"
                      label={t('settings.switching.moveDown', { name: title })}
                      disabled={action.busy || i === queue.length - 1}
                      onClick={() => move(i, 1)}
                    />
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={t('settings.switching.removeNamed', { name: title })}
                      disabled={action.busy}
                      onClick={() => save({ queue: queue.filter((_, j) => j !== i) })}
                    >
                      {t('settings.actions.remove')}
                    </Button>
                  </span>
                </li>
              )
            })}
          </ol>
        </Panel>
      )}
      {rest.length > 0 && (
        <Field label={t('settings.switching.addTo')}>
          <Select
            value=""
            disabled={action.busy}
            onChange={(e) => {
              const a = rest.find((r) => key(r) === e.target.value)
              if (a) save({ queue: [...queue, a] })
            }}
          >
            <option value="">{t('settings.switching.choose')}</option>
            {rest.map((a) => (
              <option key={key(a)} value={key(a)}>
                {titleOf(a)}
              </option>
            ))}
          </Select>
        </Field>
      )}
    </Section>
  )
}
