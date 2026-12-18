import { useState } from 'react'
import { api, type ComputerDoctor, type ComputerNode, forAccount } from '../api'
import { useFormat, useT } from '../i18n'
import { sameLogin } from '../session'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Alert, useAction } from './parts'

const CHECKS = [
  'install-kind',
  'privileges',
  'platform',
  'service-manager',
  'uac',
  'install',
  'program',
  'service',
  'unit',
  'linger',
  'state',
  'credential',
  'clis',
  'chrome',
  'display',
  'awake',
  'git',
  'handoff',
  'account',
  'accounts',
  'records',
  'supervisor',
  'gate-state',
  'gate-hidden',
  'gate-rights',
  'gate-process',
  'session',
  'log',
  'sandbox',
  'sip',
  'background-items',
  'node-token',
  'process-protection',
] as const

const STATES = ['ok', 'failed', 'not-checked', 'needs-admin'] as const

const TONES: Record<(typeof STATES)[number], BadgeTone> = {
  ok: 'success',
  failed: 'danger',
  'not-checked': 'neutral',
  'needs-admin': 'warning',
}

function known<T extends string>(list: readonly T[], value: string): T | undefined {
  return list.find((item) => item === value)
}

function StateBadge({ state, stale }: { state: string; stale: boolean }) {
  const t = useT()
  const word = known(STATES, state)
  if (!word) return <Badge tone="neutral">{t('settings.computers.checks.state.unknown')}</Badge>
  return (
    <Badge tone={stale && word === 'ok' ? 'neutral' : TONES[word]}>
      {t(`settings.computers.checks.state.${word}`)}
    </Badge>
  )
}

export function ComputerChecks({
  node,
  user,
  onChecked,
  onClose,
}: {
  node: ComputerNode
  user: number
  onChecked: (doctor: ComputerDoctor) => void
  onClose: () => void
}) {
  const t = useT()
  const f = useFormat()
  const [doctor, setDoctor] = useState<ComputerDoctor | null>(node.doctor)
  const action = useAction()
  const stale = !node.online || doctor?.stale === true

  const again = async () => {
    const mine = sameLogin()
    await action.run(async () => {
      const next = await api<ComputerDoctor>(`/api/me/nodes/${node.id}/doctor`, {
        method: 'POST',
        body: {},
        headers: forAccount(user),
      })
      if (!mine()) return
      setDoctor(next)
      onChecked(next)
    })
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title={t('settings.computers.checks.title', { name: node.name })}
      actions={
        <>
          <Button onClick={again} loading={action.busy} disabled={!node.online}>
            {t('settings.computers.checks.again')}
          </Button>
          <Button onClick={onClose}>{t('settings.computers.done')}</Button>
        </>
      }
    >
      <div className="settings-form">
        <p className="settings-text">{t('settings.computers.checks.help')}</p>
        <Alert error={action.error} />
        {!node.online && <Notice tone="warning">{t('settings.computers.checks.offline')}</Notice>}
        {node.online && doctor?.stale && <Notice tone="warning">{t('settings.computers.checks.stale')}</Notice>}
        {!doctor && <p className="settings-muted">{t('settings.computers.checks.none')}</p>}
        {doctor && (
          <>
            <p className="settings-muted">
              {t('settings.computers.checks.readAt', { time: f.dateTime(doctor.read_at) })}
            </p>
            <Rows label={t('settings.computers.checks.title', { name: node.name })}>
              {doctor.checks.map((line) => {
                const check = known(CHECKS, line.check)
                return (
                  <Row
                    key={line.check}
                    title={
                      <span className="computers-name">
                        {check
                          ? t(`settings.computers.checks.check.${check}`)
                          : t('settings.computers.checks.unknownCheck')}
                      </span>
                    }
                    status={<StateBadge state={line.state} stale={stale} />}
                  />
                )
              })}
            </Rows>
          </>
        )}
      </div>
    </Dialog>
  )
}
