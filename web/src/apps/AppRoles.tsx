import { useState } from 'react'
import { type AppAccess, type AppGrant, type AppRole, api, errorText, type SpaceMember } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { type Column, Table } from '../ui/Table'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { LoadingRows } from './AppsLoading'
import './Apps.css'

const ROLES: AppRole[] = ['builder', 'publisher', 'user', 'data_manager', 'reader']
const DEFAULT = 'default'

type Who = { key: string; name: string }
type RolePreview = {
  confirmation: string
  changes: { id: number; name: string; before: AppAccess; after: AppAccess }[]
}
const CAPABILITIES = ['view', 'design', 'publish', 'submit', 'manage_roles', 'read_records', 'modify_records'] as const

export function AppRoles({ base, spaceBase }: { base: string; spaceBase: string }) {
  const loaded = useLoad(
    () =>
      Promise.all([
        api<{ grants: AppGrant[] }>(`${base}/roles`),
        api<{ members: SpaceMember[] }>(`${spaceBase}/members`),
      ]),
    [base, spaceBase],
  )
  if (loaded.error) return <Notice tone="danger">{loaded.error}</Notice>
  if (!loaded.data) return <LoadingRows count={3} />
  const [roles, members] = loaded.data
  return <RolesForm base={base} grants={roles.grants} members={members.members} />
}

function RolesForm({ base, grants, members }: { base: string; grants: AppGrant[]; members: SpaceMember[] }) {
  const t = useT()
  const who: Who[] = [
    { key: DEFAULT, name: t('apps.roles.everyoneElse') },
    ...members.map((m) => ({ key: String(m.id), name: m.name })),
  ]
  const [chosen, setChosen] = useState<Record<string, AppRole[]>>(() =>
    Object.fromEntries(grants.map((g) => [g.user_id === null ? DEFAULT : String(g.user_id), g.roles])),
  )
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [saved, setSaved] = useState(false)
  const [preview, setPreview] = useState<RolePreview | null>(null)

  const toggle = (key: string, role: AppRole) => {
    setSaved(false)
    setChosen((c) => {
      const has = c[key] ?? []
      return { ...c, [key]: has.includes(role) ? has.filter((r) => r !== role) : [...has, role] }
    })
  }
  const save = async () => {
    setBusy(true)
    const body = {
      grants: who
        .filter((w) => (chosen[w.key] ?? []).length > 0)
        .map((w) => ({ user_id: w.key === DEFAULT ? null : Number(w.key), roles: chosen[w.key] })),
    }
    try {
      if (!preview) {
        const result = await api<RolePreview>(`${base}/roles/preview`, { method: 'POST', body })
        setPreview(result)
      } else {
        await api(`${base}/roles`, { method: 'PUT', body: { ...body, confirmation: preview.confirmation } })
        setPreview(null)
        setSaved(true)
      }
      setError(null)
    } catch (e) {
      setError(errorText(e))
      setPreview(null)
    }
    setBusy(false)
  }

  const columns: Column<Who>[] = [
    { key: 'who', header: t('apps.roles.member'), rowHeader: true, cell: (w) => w.name },
    ...ROLES.map((r) => ({
      key: r,
      header: t(`apps.roles.${r}`),
      cell: (w: Who) => (
        <Checkbox
          checked={(chosen[w.key] ?? []).includes(r)}
          onChange={() => toggle(w.key, r)}
          label={
            <VisuallyHidden>{t('apps.roles.checkbox', { role: t(`apps.roles.${r}`), name: w.name })}</VisuallyHidden>
          }
        />
      ),
    })),
  ]

  return (
    <div className="apps-stack">
      {preview ? (
        <>
          <h3>{t('apps.roles.reviewTitle')}</h3>
          <p className="apps-note">{t('apps.roles.reviewHelp')}</p>
          {preview.changes.length === 0 ? (
            <p>{t('apps.roles.noChanges')}</p>
          ) : (
            <ul className="apps-list">
              {preview.changes.map((change) => (
                <li key={change.id}>
                  <strong>{change.name}</strong>
                  <ul>
                    {CAPABILITIES.filter((cap) => change.before[cap] !== change.after[cap]).map((cap) => {
                      const value = (v: boolean | 'none' | 'own' | 'all') =>
                        typeof v === 'boolean' ? (v ? 'yes' : 'no') : v
                      return (
                        <li key={cap}>
                          {t('apps.roles.impact', {
                            capability: t(`apps.roles.cap_${cap}`),
                            before: t(`apps.roles.value_${value(change.before[cap])}`),
                            after: t(`apps.roles.value_${value(change.after[cap])}`),
                          })}
                        </li>
                      )
                    })}
                  </ul>
                </li>
              ))}
            </ul>
          )}
        </>
      ) : (
        <>
          <p className="apps-note">{t('apps.roles.intro')}</p>
          <ul className="apps-list apps-note">
            {ROLES.map((r) => (
              <li key={r}>{t('apps.roles.line', { role: t(`apps.roles.${r}`), help: t(`apps.roles.${r}Help`) })}</li>
            ))}
          </ul>
          <p className="apps-note">{t('apps.roles.clearNote')}</p>
          <Panel>
            <Table caption={t('apps.roles.caption')} columns={columns} rows={who} rowKey={(w) => w.key} />
          </Panel>
        </>
      )}
      {error && <Notice tone="danger">{error}</Notice>}
      <div className="apps-actions">
        {preview && (
          <Button disabled={busy} onClick={() => setPreview(null)}>
            {t('apps.roles.back')}
          </Button>
        )}
        <Button variant="primary" loading={busy} onClick={save}>
          {preview ? t('apps.save') : t('apps.roles.review')}
        </Button>
        {saved && (
          <p role="status" className="apps-note">
            {t('apps.roles.saved')}
          </p>
        )}
      </div>
    </div>
  )
}
