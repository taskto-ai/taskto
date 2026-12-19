import type { ReactNode } from 'react'
import { api, type MyStorage, type SpaceUsage, type StorageReport, type StorageSources, usagePath } from '../api'
import { type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Details } from '../ui/Details'
import { EmptyState } from '../ui/EmptyState'
import { Meter as UsageBar } from '../ui/Meter'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import type { Scope } from './areas'
import { Alert, Loading, Section, SettingsTab } from './parts'

export function StorageTab({ workspace, scope, admin }: { workspace: number; scope: Scope; admin: boolean }) {
  return scope === 'workspace' ? (
    <AdminStorage workspace={workspace} />
  ) : (
    <MemberStorage workspace={workspace} admin={admin} />
  )
}

function usesOrganization(sources: StorageSources): boolean {
  return sources.workspace === 'organization' || sources.user === 'organization'
}

function AdminStorage({ workspace }: { workspace: number }) {
  const t = useT()
  const f = useFormat()
  const report = useLoad(() => api<StorageReport>(usagePath(workspace)), [workspace])
  const r = report.data
  const spaces = r ? [...r.spaces].sort((a, b) => b.total - a.total || a.id - b.id) : []
  return (
    <SettingsTab title={t('settings.storage.title')} help={t('settings.storage.intro')}>
      <Alert error={report.error} />
      {!r && !report.error && <Loading />}
      {r && (
        <Panel plain className="settings-panel-body">
          <div className="settings-storage-total">
            <span className="settings-person-name">
              {t('settings.storage.workspace')}
              {fullness(t, r.total, r.quota.workspace)}
            </span>
            <Meter
              label={t('settings.storage.workspace')}
              used={r.total}
              limit={r.quota.workspace}
              text={
                r.quota.workspace > 0
                  ? t('settings.storage.usedOf', { used: f.bytes(r.total), limit: f.bytes(r.quota.workspace) })
                  : t('settings.storage.usedNoLimit', { used: f.bytes(r.total) })
              }
            />
          </div>
          <p className="settings-muted">
            {r.quota.user > 0
              ? t('settings.storage.userQuota', { limit: f.bytes(r.quota.user) })
              : t('settings.storage.userNoQuota')}
          </p>
          {usesOrganization(r.quota_sources) && (
            <p className="settings-muted">{t('settings.storage.organizationLimit')}</p>
          )}
        </Panel>
      )}
      {r &&
        ((r.quota.workspace > 0 && r.total >= r.quota.workspace) ||
          spaces.some((s) => s.limit > 0 && s.total >= s.limit)) && (
          <p className="settings-muted">{t('settings.storage.fullHelp')}</p>
        )}
      {r && (
        <Section title={t('settings.storage.spaces')}>
          <p className="settings-muted">{t('settings.storage.spacesHelp')}</p>
          {spaces.length > 0 ? (
            <Panel>
              <Rows label={t('settings.storage.spaces')}>
                {spaces.map((s) => (
                  <SpaceRow key={s.id} space={s} />
                ))}
              </Rows>
            </Panel>
          ) : (
            <EmptyState title={t('settings.storage.noSpaces')} />
          )}
        </Section>
      )}
    </SettingsTab>
  )
}

function MemberStorage({ workspace, admin }: { workspace: number; admin: boolean }) {
  const t = useT()
  const f = useFormat()
  const mine = useLoad(() => api<MyStorage>(`${usagePath(workspace)}/me`), [workspace])
  const m = mine.data
  return (
    <SettingsTab title={t('settings.storage.title')} help={t('settings.storage.yoursIntro')}>
      <Alert error={mine.error} />
      {!m && !mine.error && <Loading />}
      {m && !m.space && <EmptyState title={t('settings.storage.noPrivate')} />}
      {m?.space && (
        <Panel>
          <Rows>
            <SpaceRow space={m.space} own />
          </Rows>
        </Panel>
      )}
      {m?.space && m.space.limit > 0 && m.space.total >= m.space.limit && (
        <p className="settings-muted">{t(admin ? 'settings.storage.fullHelp' : 'settings.storage.fullHelpMember')}</p>
      )}
      {m && usesOrganization(m.quota_sources) && (
        <p className="settings-muted">{t('settings.storage.organizationLimit')}</p>
      )}
      {m && m.quota.workspace > 0 && (
        <p className="settings-muted">{t('settings.storage.workspaceQuota', { limit: f.bytes(m.quota.workspace) })}</p>
      )}
    </SettingsTab>
  )
}

function SpaceRow({ space, own }: { space: SpaceUsage; own?: boolean }) {
  const t = useT()
  const f = useFormat()
  const name = own
    ? t('settings.storage.privateYours')
    : space.owner
      ? t('settings.storage.privateOf', { name: space.owner.name })
      : space.name
  return (
    <Row
      title={name}
      status={fullness(t, space.total, space.limit)}
      detail={
        <span className="settings-row-extra">
          {space.owner && !own && <span>{space.owner.email}</span>}
          <Details
            items={[
              t('settings.storage.breakdownDocuments', { size: f.bytes(space.knowledge_versioned) }),
              t('settings.storage.breakdownFiles', { size: f.bytes(space.knowledge_unversioned) }),
              t('settings.storage.breakdownPhotos', { size: f.bytes(space.attachments) }),
              t('settings.storage.breakdownRecords', { size: f.bytes(space.records) }),
            ]}
          />
          <Meter
            label={name}
            used={space.total}
            limit={space.limit}
            text={
              space.limit > 0
                ? t('settings.storage.usedOf', { used: f.bytes(space.total), limit: f.bytes(space.limit) })
                : t('settings.storage.total', { used: f.bytes(space.total) })
            }
          />
        </span>
      }
    />
  )
}

function fullness(t: T, used: number, limit: number): ReactNode {
  if (limit <= 0) return null
  if (used >= limit) return <Badge tone="danger">{t('settings.storage.full')}</Badge>
  if (used >= limit * 0.9) return <Badge tone="warning">{t('settings.storage.nearlyFull')}</Badge>
  return null
}

function Meter({ label, used, limit, text }: { label: string; used: number; limit: number; text: string }) {
  return (
    <span className="settings-meter">
      <span>{text}</span>
      {limit > 0 && <UsageBar value={Math.min(used, limit)} max={limit} label={label} />}
    </span>
  )
}
