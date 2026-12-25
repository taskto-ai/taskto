import { type FormEvent, useEffect, useId, useState } from 'react'
import { useFormat } from '../i18n'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Switch } from '../ui/Switch'
import type { Bridge, Overview, Setting } from './bridge'
import { useStop } from './Connection'
import { type PanelKey, usePanelT } from './i18n'
import { ActionError, errorText, Loaded, Section, useAct, useReply } from './parts'

type Kind =
  | { control: 'switch'; on: string; off: string; byDefault: boolean }
  | { control: 'text' }
  | { control: 'number' }
  | { control: 'megabytes' }

interface Known {
  key: string
  label: PanelKey
  hint?: PanelKey
  kind: Kind
}

const YES_NO: Kind = { control: 'switch', on: 'true', off: 'false', byDefault: false }

const GROUPS: { title: PanelKey; settings: Known[] }[] = [
  {
    title: 'panel.settings.browser',
    settings: [
      {
        key: 'browser.chrome',
        label: 'panel.settings.chrome',
        hint: 'panel.settings.chromeHint',
        kind: { control: 'text' },
      },
      {
        key: 'browser.allow_lan',
        label: 'panel.settings.browserLan',
        hint: 'panel.settings.browserLanHint',
        kind: YES_NO,
      },
    ],
  },
  {
    title: 'panel.settings.agents',
    settings: [
      {
        key: 'cli.workdir',
        label: 'panel.settings.workdir',
        hint: 'panel.settings.workdirHint',
        kind: { control: 'text' },
      },
      {
        key: 'cli.allow_unprompted',
        label: 'panel.settings.unprompted',
        hint: 'panel.settings.unpromptedHint',
        kind: YES_NO,
      },
      {
        key: 'cli.keep_awake',
        label: 'panel.settings.awake',
        kind: { control: 'switch', on: 'on', off: 'off', byDefault: true },
      },
      {
        key: 'cli.tunnel_grace',
        label: 'panel.settings.grace',
        hint: 'panel.settings.graceHint',
        kind: { control: 'number' },
      },
    ],
  },
  {
    title: 'panel.settings.network',
    settings: [
      { key: 'home.allow_lan', label: 'panel.settings.homeLan', hint: 'panel.settings.homeLanHint', kind: YES_NO },
      {
        key: 'home.allow_ports',
        label: 'panel.settings.homePorts',
        hint: 'panel.settings.homePortsHint',
        kind: { control: 'text' },
      },
    ],
  },
  {
    title: 'panel.settings.files',
    settings: [
      {
        key: 'files.max_upload',
        label: 'panel.settings.maxUpload',
        hint: 'panel.settings.sizeHint',
        kind: { control: 'megabytes' },
      },
      {
        key: 'files.max_staging',
        label: 'panel.settings.maxStaging',
        hint: 'panel.settings.sizeHint',
        kind: { control: 'megabytes' },
      },
    ],
  },
]

const HIDDEN = ['updates']
const KNOWN = new Set([...GROUPS.flatMap((group) => group.settings.map((setting) => setting.key)), ...HIDDEN])
const MEGABYTE = 1024 * 1024

type Format = ReturnType<typeof useFormat>

const PLAIN: Intl.NumberFormatOptions = { useGrouping: false, maximumFractionDigits: 6 }

function shown(kind: Kind, value: string, f: Format): string {
  if (kind.control !== 'megabytes' || value === '') return value
  const bytes = Number(value)
  return Number.isFinite(bytes) ? f.number(bytes / MEGABYTE, PLAIN) : value
}

function numberIn(typed: string, f: Format): number | null {
  const decimal = f.number(1.5, PLAIN).charAt(1)
  const couldBeThousands = /^\d{1,3}[.,]\d{3}$/.test(typed) && !typed.includes(decimal)
  if (couldBeThousands || !/^\d+(?:[.,]\d+)?$/.test(typed)) return null
  const number = Number(typed.replace(',', '.'))
  return number > 0 ? number : null
}

function stored(kind: Kind, typed: string, f: Format): string | null {
  const value = typed.trim()
  if (value === '' || kind.control === 'text' || kind.control === 'switch') return value
  const number = numberIn(value, f)
  if (number === null) return null
  return String(kind.control === 'megabytes' ? Math.max(1, Math.round(number * MEGABYTE)) : number)
}

interface ControlProps {
  known: Known
  value: string
  readOnly: boolean
  save: (value: string) => Promise<void>
}

function SwitchSetting({ known, kind, value, readOnly, save }: ControlProps & { kind: Kind & { control: 'switch' } }) {
  const t = usePanelT()
  const act = useAct()
  const hint = useId()
  const [wanted, setWanted] = useState<boolean | null>(null)
  const change = async (on: boolean) => {
    if (act.busy) return
    setWanted(on)
    await act.run(() => save(on ? kind.on : kind.off))
    setWanted(null)
  }
  return (
    <div className="desktop-panel-switch">
      <Switch
        label={t(known.label)}
        checked={wanted ?? (value === '' ? kind.byDefault : value === kind.on)}
        disabled={readOnly}
        aria-describedby={known.hint ? hint : undefined}
        onChange={(e) => change(e.target.checked)}
      />
      {known.hint && (
        <p className="desktop-panel-hint" id={hint}>
          {t(known.hint)}
        </p>
      )}
      <ActionError error={act.error} />
    </div>
  )
}

function TextSetting({ known, value, readOnly, save }: ControlProps) {
  const t = usePanelT()
  const act = useAct()
  const [typed, setTyped] = useState<string | null>(null)
  const [invalid, setInvalid] = useState(false)
  const f = useFormat()
  const now = shown(known.kind, value, f)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (typed === null) return
    const next = stored(known.kind, typed, f)
    setInvalid(next === null)
    if (next === null) return
    if (await act.run(() => save(next))) setTyped((latest) => (latest === typed ? null : latest))
  }
  const error = invalid ? t('panel.settings.notNumber') : act.error !== null ? errorText(t, act.error) : undefined
  return (
    <form className="desktop-panel-line" onSubmit={submit}>
      <Field label={t(known.label)} hint={known.hint && t(known.hint)} error={error}>
        <Input
          value={typed ?? now}
          inputMode={known.kind.control === 'text' ? undefined : 'decimal'}
          placeholder={t('panel.settings.default')}
          readOnly={readOnly}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => {
            setTyped(e.target.value)
            setInvalid(false)
          }}
        />
      </Field>
      {!readOnly && (
        <Button
          type="submit"
          loading={act.busy}
          disabled={typed === null || typed === now}
          aria-label={t('common.labelFor', { label: t('panel.save'), name: t(known.label) })}
        >
          {t('panel.save')}
        </Button>
      )}
    </form>
  )
}

function Control(props: ControlProps) {
  const { kind } = props.known
  return kind.control === 'switch' ? <SwitchSetting {...props} kind={kind} /> : <TextSetting {...props} />
}

export function Settings({
  bridge,
  view,
  readOnly,
  refresh,
}: {
  bridge: Bridge
  view: Overview
  readOnly: boolean
  refresh: () => Promise<void>
}) {
  const t = usePanelT()
  const settings = useReply(bridge.settings)
  const act = useAct()
  const [changed, setChanged] = useState(false)
  const { dialog, mayStop, stop } = useStop(bridge, view.activity?.running.length ?? 0)
  const running = view.client === 'running'
  useEffect(() => {
    if (!running) setChanged(false)
  }, [running])
  const save = async (key: string, value: string) => {
    await bridge.setSetting(key, value)
    if (settings.data) settings.put(settings.data.map((item) => (item.key === key ? { key, value } : item)))
    if (running) setChanged(true)
    await settings.reload()
  }
  const restart = async () => {
    if (!(await mayStop(t('panel.settings.restartTitle'), t('panel.settings.restartNow')))) return
    const restarted = await act.run(async () => {
      await stop()
      await bridge.start()
    })
    if (restarted) setChanged(false)
    await refresh()
  }
  const notice = changed && running && !readOnly && (
    <Notice
      action={
        <Button size="sm" loading={act.busy} onClick={restart}>
          {t('panel.settings.restartNow')}
        </Button>
      }
    >
      {t('panel.settings.restart')}
    </Notice>
  )
  const groups = (list: Setting[]) => {
    const values = new Map(list.map((setting) => [setting.key, setting.value]))
    const here = GROUPS.map((group) => ({
      ...group,
      settings: group.settings.filter((known) => values.has(known.key)),
    })).filter((group) => group.settings.length > 0)
    const others = list.filter((setting) => !KNOWN.has(setting.key))
    if (here.length === 0 && others.length === 0)
      return (
        <Section title={t('panel.settings.browser')}>
          <EmptyState title={t('panel.settings.none')} />
        </Section>
      )
    return (
      <>
        {here.map((group) => (
          <Section key={group.title} title={t(group.title)}>
            <div className="desktop-panel-form">
              {group.settings.map((known) => (
                <Control
                  key={known.key}
                  known={known}
                  value={values.get(known.key) ?? ''}
                  readOnly={readOnly}
                  save={(value) => save(known.key, value)}
                />
              ))}
            </div>
          </Section>
        ))}
        {others.length > 0 && (
          <Section title={t('panel.settings.other')}>
            <Panel>
              <Rows label={t('panel.settings.other')}>
                {others.map((setting) => (
                  <Row
                    key={setting.key}
                    title={setting.key}
                    status={setting.value === '' ? t('panel.settings.default') : setting.value}
                  />
                ))}
              </Rows>
            </Panel>
          </Section>
        )}
      </>
    )
  }
  return (
    <>
      {dialog}
      {(notice || act.error !== null) && (
        <div className="desktop-panel-notices">
          {notice}
          <ActionError error={act.error} />
        </div>
      )}
      <Loaded reply={settings} rows={4}>
        {groups}
      </Loaded>
    </>
  )
}
