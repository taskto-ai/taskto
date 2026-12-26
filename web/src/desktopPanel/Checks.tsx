import { useEffect, useRef, useState } from 'react'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Textarea } from '../ui/Textarea'
import type { Bridge, Check, CheckResult } from './bridge'
import type { ServiceView } from './Connection'
import { en } from './catalog'
import { usePanelT } from './i18n'
import { ActionError, Section, useAct } from './parts'

const TONES = { ok: 'success', failed: 'danger', 'not-checked': 'neutral', 'needs-admin': 'warning' } as const

type Status = keyof typeof TONES

const known = (status: string): Status | null => {
  if (status === 'needs-root') return 'needs-admin'
  return Object.hasOwn(TONES, status) ? (status as Status) : null
}

const { name: NAMES, repair: REPAIRS } = en.panel.checks
const named = (id: string) => (Object.hasOwn(NAMES, id) ? (id as keyof typeof NAMES) : null)
const repaired = (id: string) => (Object.hasOwn(REPAIRS, id) ? (id as keyof typeof REPAIRS) : null)
const ORDER: Record<Status, number> = { failed: 0, 'needs-admin': 1, 'not-checked': 2, ok: 3 }
const rank = (check: Check) => ORDER[known(check.status) ?? 'not-checked']

const OF_THE_SERVICE = ['program', 'service']

function CheckRow({ check, service }: { check: Check; service: ServiceView }) {
  const t = usePanelT()
  const status = known(check.status)
  const name = named(check.id)
  const repair = repaired(check.id)
  const absent = service === 'none' && status === 'not-checked' && OF_THE_SERVICE.includes(check.id)
  const tone: BadgeTone = status ? TONES[status] : 'neutral'
  return (
    <Row
      title={name ? t(`panel.checks.name.${name}`) : check.what}
      detail={absent ? t('panel.checks.noService') : check.note}
      status={<Badge tone={tone}>{t(`panel.checks.status.${status ?? 'unknown'}`)}</Badge>}
    >
      {check.fix && status !== 'ok' && (
        <>
          <p className="desktop-panel-hint">{t('panel.checks.fix')}</p>
          <p className="desktop-panel-text desktop-panel-said">
            {repair ? t(`panel.checks.repair.${repair}`) : check.fix}
          </p>
        </>
      )}
    </Row>
  )
}

function Summary({ result }: { result: CheckResult }) {
  const t = usePanelT()
  if (result.ok) return <Notice tone="success">{t('panel.checks.allGood')}</Notice>
  const count = result.checks.filter((check) => check.status === 'failed').length
  if (count === 0) return <Notice tone="danger">{t('panel.checks.failedNoList')}</Notice>
  return <Notice tone="danger">{t('panel.checks.problems', { count })}</Notice>
}

export function Checks({ bridge, service }: { bridge: Bridge; service: ServiceView }) {
  const t = usePanelT()
  const act = useAct()
  const [result, setResult] = useState<CheckResult | null>(null)
  const run = () => act.run(async () => setResult(await bridge.checks()))
  return (
    <Section
      title={t('panel.checks.title')}
      help={t('panel.checks.intro')}
      actions={
        <Button loading={act.busy} onClick={run}>
          {t(result ? 'panel.checks.again' : 'panel.checks.run')}
        </Button>
      }
    >
      <ActionError error={act.error} />
      {result && <Summary result={result} />}
      {result && result.checks.length > 0 && (
        <Panel>
          <Rows label={t('panel.checks.title')}>
            {result.checks
              .toSorted((a, b) => rank(a) - rank(b))
              .map((check) => (
                <CheckRow key={check.id} check={check} service={service} />
              ))}
          </Rows>
        </Panel>
      )}
    </Section>
  )
}

const NEAR_THE_END = 24

export function Log({ lines, visible }: { lines: string[]; visible: boolean }) {
  const t = usePanelT()
  const box = useRef<HTMLTextAreaElement>(null)
  const following = useRef(true)
  const text = lines.join('\n')
  useEffect(() => {
    const el = box.current
    if (el && visible && text && following.current) el.scrollTop = el.scrollHeight
  }, [text, visible])
  return (
    <Section title={t('panel.log.title')}>
      {lines.length === 0 ? (
        <EmptyState title={t('panel.log.none')}>{t('panel.log.noneText')}</EmptyState>
      ) : (
        <Field label={t('panel.log.label')}>
          <Textarea
            ref={box}
            className="desktop-panel-log"
            readOnly
            rows={14}
            value={text}
            spellCheck={false}
            onScroll={(e) => {
              const el = e.currentTarget
              following.current = el.scrollHeight - el.scrollTop - el.clientHeight < NEAR_THE_END
            }}
          />
        </Field>
      )}
    </Section>
  )
}
