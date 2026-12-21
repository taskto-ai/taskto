import { useEffect, useMemo, useState } from 'react'
import {
  ApiError,
  type AppRole,
  api,
  applyStarterPack,
  errorText,
  previewStarterPack,
  type Space,
  type StarterPackItem,
  type StarterPackLocale,
  type StarterPackPlan,
  type StarterPackResult,
  type StarterPackSummary,
  ws,
} from '../api'
import { localeName, useT } from '../i18n'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import './StarterPacks.css'
import { Alert, FormError, Loading, useAction } from './parts'
import { StarterPackResultView } from './StarterPackResultView'
import { canChoose, choose, PACK_LOCALES, stateText, stateTone } from './starterPacks'

type Applied = { result: StarterPackResult; items: StarterPackItem[]; spaces: Space[] }

function usePlan(workspace: number, pack: string, locale: StarterPackLocale, selected: string[]) {
  const [state, setState] = useState<{ plan?: StarterPackPlan; error: string | null; loading: boolean }>({
    error: null,
    loading: true,
  })
  const [tick, setTick] = useState(0)
  const wanted = selected.join('\n')
  const request = useMemo(
    () => ({ workspace, pack, locale, selected: wanted === '' ? [] : wanted.split('\n'), tick }),
    [workspace, pack, locale, wanted, tick],
  )
  useEffect(() => {
    let live = true
    setState((s) => ({ ...s, loading: true, error: null }))
    previewStarterPack(request.workspace, request.pack, request.locale, request.selected).then(
      (plan) => live && setState({ plan, error: null, loading: false }),
      (e: unknown) => live && setState((s) => ({ ...s, error: errorText(e), loading: false })),
    )
    return () => {
      live = false
    }
  }, [request])
  return { ...state, reload: () => setTick((n) => n + 1) }
}

export function StarterPackDialog({
  workspace,
  pack,
  initialLocale,
  onClose,
  onApplied,
}: {
  workspace: number
  pack: StarterPackSummary
  initialLocale: StarterPackLocale
  onClose: () => void
  onApplied: () => void
}) {
  const t = useT()
  const action = useAction()
  const [locale, setLocale] = useState(initialLocale)
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const [applied, setApplied] = useState<Applied | null>(null)
  const keys = useMemo(() => [...selected].sort(), [selected])
  const plan = usePlan(workspace, pack.id, locale, keys)
  const items = plan.plan?.items
  const creatable = items?.filter((item) => item.state === 'create').length ?? 0
  const ready = plan.plan !== undefined && !plan.loading && creatable > 0 && !action.busy

  const apply = async () => {
    if (!plan.plan || !ready) return
    const digest = plan.plan.digest
    const shown = plan.plan.items
    await action.run(async () => {
      try {
        const result = await applyStarterPack(workspace, pack.id, locale, keys, digest)
        const spaces = await api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then(
          (r) => r.spaces,
          () => [],
        )
        setApplied({ result, items: shown, spaces })
        onApplied()
      } catch (error) {
        if (error instanceof ApiError && (error.code === 'starter_pack_changed' || error.code === 'starter_pack_busy'))
          plan.reload()
        throw error
      }
    })
  }

  return (
    <Dialog
      open
      size="lg"
      onClose={action.busy ? () => {} : onClose}
      title={t('settings.starterPacks.dialogTitle', { pack: pack.name })}
      actions={
        applied ? (
          <Button variant="primary" onClick={onClose}>
            {t('settings.starterPacks.close')}
          </Button>
        ) : (
          <>
            <Button onClick={onClose} disabled={action.busy}>
              {t('common.cancel')}
            </Button>
            <Button variant="primary" onClick={apply} loading={action.busy} disabled={!ready}>
              {t('settings.starterPacks.apply')}
            </Button>
          </>
        )
      }
    >
      <div className="settings-form starter-packs-body">
        <div role="status" className="starter-packs-live">
          {applied &&
            t('settings.starterPacks.resultSummary', {
              created: applied.result.created,
              before: applied.result.applied_before,
              skipped: applied.result.skipped,
              refused: applied.result.refused,
            })}
        </div>
        {applied ? (
          <StarterPackResultView workspace={workspace} pack={pack.name} {...applied} />
        ) : (
          <>
            <Notice tone="info">{t('settings.starterPacks.scope')}</Notice>
            <Field label={t('settings.starterPacks.language')} hint={t('settings.starterPacks.languageHint')}>
              <Select value={locale} onChange={(e) => setLocale(e.target.value === 'pt-BR' ? 'pt-BR' : 'en')}>
                {PACK_LOCALES.map((tag) => (
                  <option key={tag} value={tag}>
                    {localeName(tag)}
                  </option>
                ))}
              </Select>
            </Field>
            {plan.error && (
              <div className="starter-packs-failed">
                <Alert error={`${t('settings.starterPacks.planFailed')} ${plan.error}`} />
                <Button size="sm" onClick={plan.reload}>
                  {t('settings.starterPacks.retry')}
                </Button>
              </div>
            )}
            {items === undefined && !plan.error && <Loading lines={4} />}
            {items && (
              <ul
                className="starter-packs-plan"
                aria-label={t('settings.starterPacks.planCaption')}
                aria-busy={plan.loading}
              >
                {items.map((item) => (
                  <PlanItem
                    key={item.key}
                    item={item}
                    items={items}
                    selected={selected}
                    onChoose={(on) => setSelected(choose(items, selected, item.key, on))}
                  />
                ))}
              </ul>
            )}
            <p className="settings-muted">
              {selected.size === 0
                ? t('settings.starterPacks.nothingSelected')
                : t('settings.starterPacks.selectedCount', { count: creatable })}
            </p>
            <FormError error={action.error} code={action.code} />
          </>
        )}
      </div>
    </Dialog>
  )
}

function PlanItem({
  item,
  items,
  selected,
  onChoose,
}: {
  item: StarterPackItem
  items: StarterPackItem[]
  selected: ReadonlySet<string>
  onChoose: (on: boolean) => void
}) {
  const t = useT()
  const name = (key: string) => items.find((other) => other.key === key)?.name ?? key
  const parent = item.parent ? name(item.parent) : undefined
  const needs = item.needs.filter((key) => canChoose(items.find((other) => other.key === key) ?? item))
  const neededBy = selected.has(item.key)
    ? items.filter((other) => selected.has(other.key) && other.needs.includes(item.key)).map((other) => other.name)
    : []
  return (
    <li className="starter-packs-item">
      <div className="starter-packs-item-head">
        <Checkbox
          label={t('settings.starterPacks.itemLabel', {
            kind: t(`settings.starterPacks.kind.${item.kind}` as 'settings.starterPacks.kind.space'),
            name: item.name,
          })}
          checked={selected.has(item.key)}
          disabled={!canChoose(item)}
          onChange={(e) => onChoose(e.currentTarget.checked)}
        />
        <Badge tone={stateTone(item.state)}>{stateText(t, item.state, item.reason)}</Badge>
      </div>
      <div className="starter-packs-item-body">
        {parent && <p className="settings-muted">{t('settings.starterPacks.in', { space: parent })}</p>}
        {needs.length > 0 && (
          <p className="settings-muted">{t('settings.starterPacks.needs', { names: needs.map(name).join(', ') })}</p>
        )}
        {neededBy.length > 0 && (
          <p className="settings-muted">{t('settings.starterPacks.neededBy', { names: neededBy.join(', ') })}</p>
        )}
        {item.title && <p className="starter-packs-title">{item.title}</p>}
        {item.description && <p>{item.description}</p>}
        {item.body && <p className="starter-packs-text">{item.body}</p>}
        {item.starts_disabled && <p className="settings-muted">{t('settings.starterPacks.startsDisabled')}</p>}
        {item.terms && item.terms.length > 0 && (
          <>
            <p className="settings-muted">{t('settings.starterPacks.terms')}</p>
            <ul className="settings-list">
              {item.terms.map((term) => (
                <li key={term}>{term}</li>
              ))}
            </ul>
          </>
        )}
        {item.app?.roles && (
          <p className="settings-muted">
            {t('settings.starterPacks.templateRoles', {
              roles: [...item.app.roles.installer, ...(item.app.roles.members ?? [])]
                .map((role) => t(`apps.roles.${role as AppRole}`))
                .join(', '),
            })}
          </p>
        )}
      </div>
    </li>
  )
}
