import { useState } from 'react'
import { listStarterPacks, type StarterPackSummary } from '../api'
import { useLocale, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { EmptyState } from '../ui/EmptyState'
import { Panel } from '../ui/Panel'
import './StarterPacks.css'
import { Alert, Loading, Section, SettingsTab } from './parts'
import { StarterPackDialog } from './StarterPackDialog'
import { packLocale } from './starterPacks'

export function StarterPacksTab({ workspace }: { workspace: number }) {
  const t = useT()
  const locale = packLocale(useLocale())
  const packs = useLoad(() => listStarterPacks(workspace, locale).then((r) => r.packs), [workspace, locale])
  const [open, setOpen] = useState<StarterPackSummary | null>(null)

  return (
    <SettingsTab title={t('settings.starterPacks.title')} help={t('settings.starterPacks.help')}>
      <Alert error={packs.error} />
      {packs.data === undefined && !packs.error && <Loading lines={3} />}
      {packs.data?.length === 0 && (
        <EmptyState title={t('settings.starterPacks.none')}>{t('settings.starterPacks.noneBody')}</EmptyState>
      )}
      {packs.data && packs.data.length > 0 && (
        <ul className="starter-packs-list" aria-label={t('settings.starterPacks.listCaption')}>
          {packs.data.map((pack) => (
            <li key={pack.id}>
              <PackCard pack={pack} onOpen={() => setOpen(pack)} />
            </li>
          ))}
        </ul>
      )}
      {open && (
        <StarterPackDialog
          workspace={workspace}
          pack={open}
          initialLocale={locale}
          onClose={() => setOpen(null)}
          onApplied={packs.reload}
        />
      )}
    </SettingsTab>
  )
}

function PackCard({ pack, onOpen }: { pack: StarterPackSummary; onOpen: () => void }) {
  const t = useT()
  const applied = pack.items.filter((item) => item.applied).length
  const counts = [
    t('settings.starterPacks.count.spaces', { count: pack.counts.spaces }),
    t('settings.starterPacks.count.boards', { count: pack.counts.boards }),
    t('settings.starterPacks.count.glossaries', { count: pack.counts.glossaries }),
    t('settings.starterPacks.count.skills', { count: pack.counts.skills }),
    t('settings.starterPacks.count.apps', { count: pack.counts.apps }),
  ].filter((_, index) => Object.values(pack.counts)[index] > 0)
  return (
    <Panel as="div" className="starter-packs-card">
      <Section
        title={pack.name}
        help={pack.description}
        level={3}
        actions={
          <Button
            variant="primary"
            aria-label={t('settings.starterPacks.chooseNamed', { pack: pack.name })}
            onClick={onOpen}
          >
            {t('settings.starterPacks.choose')}
          </Button>
        }
      >
        <Details items={counts} />
        <p className="settings-muted">
          {applied === pack.items.length
            ? t('settings.starterPacks.allApplied')
            : t('settings.starterPacks.appliedOf', { applied, total: pack.items.length })}
        </p>
      </Section>
    </Panel>
  )
}
