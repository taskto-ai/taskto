import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { PaperPlane } from '../ui/PaperPlane'
import { Switch } from '../ui/Switch'
import type { Bridge, Update } from './bridge'
import { usePanelT } from './i18n'
import { ActionError, Section, useAct } from './parts'

const BUSY: Update['state'][] = ['checking', 'downloading']
const BY_HAND: Update['state'][] = ['manual', 'failed']

function About({ update }: { update: Update }) {
  const t = usePanelT()
  const { state, reason, available } = update
  if (state === 'waiting' && reason) return t(`panel.updates.reasons.${reason}`)
  if (state === 'failed' || state === 'manual')
    return reason ? t(`panel.updates.reasons.${reason}`) : t('panel.updates.unknown')
  if (state === 'ready') return t(update.auto ? 'panel.updates.readyAuto' : 'panel.updates.ready')
  return t(`panel.updates.about.${state}`, { version: available })
}

export function Updates({ bridge, update, refresh }: { bridge: Bridge; update: Update; refresh: () => Promise<void> }) {
  const t = usePanelT()
  const act = useAct()
  const { state, available } = update
  const run = async (work: () => Promise<void>) => {
    await act.run(work)
    await refresh()
  }
  const installable = state === 'ready' || state === 'waiting'
  const failed = state === 'failed'
  const restarted = update.restarted && state === 'unchecked'
  return (
    <Section
      title={t('panel.updates.title')}
      actions={
        <>
          {available !== '' && BY_HAND.includes(state) && (
            <Button onClick={() => run(bridge.openRelease)}>{t('panel.updates.open')}</Button>
          )}
          {state !== 'unsupported' && state !== 'installing' && !installable && (
            <Button loading={act.busy || BUSY.includes(state)} onClick={() => run(bridge.checkForUpdates)}>
              {t('panel.updates.check')}
            </Button>
          )}
          {installable && (
            <Button variant="primary" loading={act.busy} onClick={() => run(bridge.restartToUpdate)}>
              {t('panel.updates.restart')}
            </Button>
          )}
        </>
      }
    >
      <p className="desktop-panel-text">
        {restarted && <PaperPlane landing compact />}{' '}
        {t(restarted ? 'panel.updates.restarted' : 'panel.updates.version', { version: update.version })}{' '}
        {available !== '' && (
          <Badge tone="info" icon="download">
            {t('panel.updates.available', { version: available })}
          </Badge>
        )}
      </p>
      <div role="status">
        {failed ? (
          <Notice tone="warning" title={t('panel.updates.failedTitle')}>
            <About update={update} />
          </Notice>
        ) : (
          <p className="desktop-panel-help">
            {state === 'ready' && <PaperPlane key={available} compact landing />}
            {state === 'installing' && <PaperPlane compact />} <About update={update} />
          </p>
        )}
      </div>
      {update.command !== '' && <code className="desktop-panel-command">{update.command}</code>}
      {state !== 'unsupported' && (
        <Switch
          label={t('panel.updates.auto')}
          checked={update.auto}
          disabled={act.busy || state === 'installing'}
          onChange={(e) => run(() => bridge.setAutoUpdates(e.target.checked))}
        />
      )}
      {update.unread && state !== 'unsupported' && <Notice tone="warning">{t('panel.updates.unread')}</Notice>}
      <ActionError error={act.error} />
    </Section>
  )
}
