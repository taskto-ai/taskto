import { useRef } from 'react'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import type { Bridge, Overview, SudoRules as Rules } from './bridge'
import { type ServiceView, useStop } from './Connection'
import { usePanelT } from './i18n'
import { ActionError, Loaded, Section, useAct, type useReply } from './parts'

function Lines({ label, lines }: { label: string; lines: string[] }) {
  if (lines.length === 0) return null
  return (
    <>
      <p className="desktop-panel-text">{label}</p>
      <ul className="desktop-panel-rules" aria-label={label}>
        {lines.map((line) => (
          <li key={line}>
            <code className="desktop-panel-command">{line}</code>
          </li>
        ))}
      </ul>
    </>
  )
}

function List({ rules }: { rules: Rules }) {
  const t = usePanelT()
  return (
    <>
      <Lines label={t('panel.sudo.rules')} lines={rules.rules} />
      <Lines label={t('panel.sudo.defaults')} lines={rules.defaults} />
      {rules.docker && (
        <Notice tone="danger" title={t('panel.sudo.dockerTitle')}>
          {t('panel.sudo.dockerText')}
        </Notice>
      )}
    </>
  )
}

function Question({
  bridge,
  view,
  service,
  rules,
  act,
  onAnswered,
}: {
  bridge: Bridge
  view: Overview
  service: ServiceView
  rules: Rules
  act: ReturnType<typeof useAct>
  onAnswered: () => Promise<void>
}) {
  const t = usePanelT()
  const { dialog, mayStop, ends } = useStop(bridge, view)
  const accept = async () => {
    if (!(await mayStop())) return
    await act.run(() => bridge.acceptSudoRules(rules.list, ends))
    await onAnswered()
  }
  const onlyDocker = rules.docker && rules.rules.length === 0
  const gone = !rules.docker && rules.rules.length === 0
  return (
    <>
      {dialog}
      <Notice tone="warning" title={t(rules.state === 'changed' ? 'panel.sudo.changedTitle' : 'panel.sudo.newTitle')}>
        <p className="desktop-panel-text">
          {t(gone ? 'panel.sudo.gone' : onlyDocker ? 'panel.sudo.whyDocker' : 'panel.sudo.why')}
        </p>
        {!gone && (
          <p className="desktop-panel-text">{t(onlyDocker ? 'panel.sudo.choiceDocker' : 'panel.sudo.choice')}</p>
        )}
      </Notice>
      <List rules={rules} />
      {!gone && <p className="desktop-panel-text">{t('panel.sudo.limits')}</p>}
      {service === 'user' && <p className="desktop-panel-text">{t('panel.sudo.service')}</p>}
      <ActionError error={act.error} />
      <span className="desktop-panel-actions">
        <Button loading={act.busy} onClick={accept}>
          {t(gone ? 'panel.sudo.acceptGone' : onlyDocker ? 'panel.sudo.acceptDocker' : 'panel.sudo.accept')}
        </Button>
      </span>
    </>
  )
}

export function SudoRules({
  bridge,
  view,
  service,
  reply,
  refresh,
}: {
  bridge: Bridge
  view: Overview
  service: ServiceView
  reply: ReturnType<typeof useReply<Rules>>
  refresh: () => Promise<void>
}) {
  const t = usePanelT()
  const act = useAct()
  const title = useRef<HTMLHeadingElement>(null)
  const state = reply.data?.state
  const told = view.client === 'running' || view.client === 'failed'
  const blocked = state === 'refused' || state === 'unchecked'
  if (service === 'protected' || (reply.error === null && (!state || state === 'none' || (blocked && told))))
    return null
  const answered = async () => {
    await Promise.all([reply.reload(), refresh()])
    title.current?.focus()
  }
  return (
    <Section title={t('panel.sudo.title')} titleRef={title}>
      <Loaded reply={reply}>
        {(rules) => (
          <>
            {(rules.state === 'refused' || rules.state === 'unchecked') && (
              <Notice tone="danger" title={t(`panel.sudo.${rules.state}Title`)}>
                <p className="desktop-panel-text">{t(`panel.sudo.${rules.state}`)}</p>
                <Lines label={t('panel.sudo.reasons')} lines={rules.reasons} />
              </Notice>
            )}
            {(rules.state === 'new' || rules.state === 'changed') && (
              <Question
                key={rules.list}
                bridge={bridge}
                view={view}
                service={service}
                rules={rules}
                act={act}
                onAnswered={answered}
              />
            )}
            {rules.state === 'accepted' && (
              <>
                <p className="desktop-panel-text">
                  <Badge tone="warning">{t('panel.sudo.restricted')}</Badge> {t('panel.sudo.restrictedText')}
                </p>
                <details className="desktop-panel-code">
                  <summary>{t('panel.sudo.show')}</summary>
                  <List rules={rules} />
                </details>
              </>
            )}
          </>
        )}
      </Loaded>
    </Section>
  )
}
