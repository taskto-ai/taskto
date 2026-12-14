import { useEffect } from 'react'
import type { AppAccess, AppDefinition } from '../api'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { IconButton } from '../ui/IconButton'
import { Panel } from '../ui/Panel'
import { AppExplorer } from './AppExplorer'
import './AppRecords.css'

export const readsRecords = (access: AppAccess) => access.read_records !== 'none'

export function RecordsEntry({ controls, onOpen }: { controls: string; onOpen: () => void }) {
  const t = useT()
  return (
    <div className="ui-about-entry">
      <Heading level={3} size="subsection" className="ui-about-entry-title">
        {t('apps.records.open')}
      </Heading>
      <Button
        size="sm"
        aria-expanded={false}
        aria-controls={controls}
        aria-label={t('apps.about.showRecords')}
        onClick={onOpen}
      >
        {t('apps.about.show')}
      </Button>
    </div>
  )
}

function scrollBox(el: HTMLElement): HTMLElement | null {
  for (let at = el.parentElement; at; at = at.parentElement) {
    const overflow = getComputedStyle(at).overflowY
    if ((overflow === 'auto' || overflow === 'scroll') && at.scrollHeight > at.clientHeight) return at
  }
  return null
}

export function AppRecords({
  id,
  open,
  onClose,
  base,
  appId,
  access,
  writable,
  definition,
  release,
  onRestored,
  leaveRef,
}: {
  id: string
  open: boolean
  onClose: () => void
  base: string
  appId: number
  access: AppAccess
  writable: boolean
  definition: AppDefinition | undefined
  release?: number
  onRestored: () => void
  leaveRef?: { current: ((go: () => void) => void) | null }
}) {
  const t = useT()
  useEffect(() => {
    const el = open ? document.getElementById(`${id}-title`) : null
    if (!el) return
    const box = scrollBox(el)
    const panel = document.getElementById(id) ?? el
    if (box) box.scrollTop += panel.getBoundingClientRect().top - box.getBoundingClientRect().top
    el.focus({ preventScroll: true })
  }, [open, id])
  if (!open || !readsRecords(access)) return null
  const canChange = writable && access.modify_records !== 'none'
  return (
    <Panel as="section" plain id={id} aria-labelledby={`${id}-title`} className="ui-records">
      <header className="ui-records-head">
        <Heading level={3} id={`${id}-title`} tabIndex={-1} className="ui-records-title">
          {t('apps.records.open')}
        </Heading>
        <IconButton icon="close" label={t('apps.records.close')} onClick={onClose} />
      </header>
      <AppExplorer
        base={base}
        appId={appId}
        definition={definition}
        release={release}
        canChange={canChange}
        modifyOwn={access.modify_records === 'own'}
        onChanged={onRestored}
        leaveRef={leaveRef}
      />
    </Panel>
  )
}
