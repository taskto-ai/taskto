import { type FormEvent, useId, useRef, useState } from 'react'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import type { Bridge, LocalModel, LocalModelCheck } from './bridge'
import { usePanelT } from './i18n'
import { ActionError, Loaded, Section, useAct, useReply } from './parts'
import { typedAddress } from './typedAddress'

const PROGRAMS = [
  { id: 'ollama', address: '127.0.0.1:11434', key: false, stated: false },
  { id: 'lmstudio', address: '127.0.0.1:1234', key: true, stated: false, note: 'panel.models.link' },
  { id: 'other', address: '', key: true, stated: true, note: 'panel.models.cloud' },
] as const

type Program = (typeof PROGRAMS)[number]

const noteOf = (program: Program) => ('note' in program ? program.note : undefined)

function Checked({ found, name }: { found: LocalModelCheck; name: string }) {
  const t = usePanelT()
  if (found.state !== 'answers')
    return (
      <Notice tone="warning" title={t(`panel.models.check.${found.state}.title`, { name })}>
        {t(`panel.models.check.${found.state}.text`, { name })}
      </Notice>
    )
  if (found.models === 0)
    return (
      <Notice tone="warning" title={t('panel.models.check.none.title', { name })}>
        {t('panel.models.check.none.text', { name })}
      </Notice>
    )
  return (
    <Notice tone="success" title={t('panel.models.check.answers', { name, count: found.models })}>
      {t('panel.models.next')}
    </Notice>
  )
}

function SetUp({
  program,
  now,
  bridge,
  onClose,
  onSet,
}: {
  program: Program
  now: LocalModel
  bridge: Bridge
  onClose: () => void
  onSet: () => void
}) {
  const t = usePanelT()
  const act = useAct()
  const formId = useId()
  const used = now.on && now.program === program.id
  const [address, setAddress] = useState(used ? now.address : program.address)
  const [key, setKey] = useState('')
  const [context, setContext] = useState(used && now.context > 0 ? String(now.context) : '')
  const [tools, setTools] = useState(used && now.tools)
  const [images, setImages] = useState(used && now.images)
  const note = noteOf(program)
  const says = t(`panel.models.says.${program.id}`)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const set = await act.run(() =>
      bridge.setLocalModel({
        program: program.id,
        address: typedAddress(address),
        key: key.trim(),
        context: Number(context),
        tools,
        images,
      }),
    )
    setKey('')
    if (set) onSet()
  }
  return (
    <Dialog
      open
      onClose={onClose}
      dismissible={!act.busy}
      title={t(`panel.models.setTitle.${program.id}`)}
      actions={
        <>
          <Button onClick={onClose} disabled={act.busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={act.busy} disabled={address.trim() === ''}>
            {t('panel.models.use')}
          </Button>
        </>
      }
    >
      <form id={formId} className="desktop-panel-form" onSubmit={submit}>
        <p className="desktop-panel-text">{t('panel.models.setText', { name: says })}</p>
        <Field
          label={t('panel.models.address')}
          hint={
            program.address
              ? t('panel.models.addressHint', { address: program.address })
              : t('panel.models.addressHintOther')
          }
        >
          <Input
            value={address}
            placeholder={program.address ? undefined : '127.0.0.1:8080'}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setAddress(e.target.value)}
          />
        </Field>
        {program.key && (
          <Field
            label={t('panel.models.key')}
            hint={t(used && now.key ? 'panel.models.keyAgain' : 'panel.models.keyHint')}
          >
            <Input
              type="password"
              value={key}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setKey(e.target.value)}
            />
          </Field>
        )}
        {program.stated && (
          <fieldset className="desktop-panel-stated">
            <legend>{t('panel.models.stated.title')}</legend>
            <p className="desktop-panel-hint">{t('panel.models.stated.help')}</p>
            <Field label={t('panel.models.stated.context')} hint={t('panel.models.stated.contextHint')}>
              <Input
                inputMode="numeric"
                pattern="[0-9]*"
                maxLength={13}
                value={context}
                autoComplete="off"
                onChange={(e) => setContext(e.target.value.replace(/[^0-9]/g, ''))}
              />
            </Field>
            <Checkbox
              label={t('panel.models.stated.tools')}
              checked={tools}
              onChange={(e) => setTools(e.target.checked)}
            />
            <Checkbox
              label={t('panel.models.stated.images')}
              checked={images}
              onChange={(e) => setImages(e.target.checked)}
            />
          </fieldset>
        )}
        <Notice title={t('panel.models.dataTitle')}>
          <p className="desktop-panel-text">{t('panel.models.data')}</p>
          {note && <p className="desktop-panel-text">{t(note)}</p>}
        </Notice>
        <ActionError error={act.error} />
      </form>
    </Dialog>
  )
}

export function LocalModels({ bridge, readOnly, paired }: { bridge: Bridge; readOnly: boolean; paired: boolean }) {
  const t = usePanelT()
  const model = useReply(bridge.localModel)
  const checking = useAct()
  const ending = useAct()
  const [found, setFound] = useState<LocalModelCheck | null>(null)
  const [setting, setSetting] = useState<Program | null>(null)
  const title = useRef<HTMLHeadingElement>(null)
  const latest = useRef(0)

  const check = async () => {
    latest.current += 1
    const mine = latest.current
    setFound(null)
    await checking.run(async () => {
      const answer = await bridge.checkLocalModel()
      if (mine === latest.current) setFound(answer)
    })
  }
  const wasSet = async () => {
    setSetting(null)
    await model.reload()
    title.current?.focus()
    await check()
  }
  const turnOff = async () => {
    latest.current += 1
    setFound(null)
    if (await ending.run(bridge.turnOffLocalModel)) {
      await model.reload()
      title.current?.focus()
    }
  }

  const row = (program: Program, now: LocalModel) => {
    const title = t(`panel.models.name.${program.id}`)
    const used = now.on && now.program === program.id
    const label = t(used ? 'panel.models.change' : 'panel.models.setUp')
    const named = (text: string) => t('common.labelFor', { label: text, name: title })
    const busy = checking.busy || ending.busy
    return (
      <Row
        key={program.id}
        title={title}
        detail={used ? t(now.key ? 'panel.models.atWithKey' : 'panel.models.at', { address: now.address }) : undefined}
        status={used && <Badge tone="success">{t('panel.models.used')}</Badge>}
        actions={
          <span className="desktop-panel-actions">
            {used && (
              <Button
                size="sm"
                aria-label={named(t('panel.models.checkNow'))}
                loading={checking.busy}
                disabled={ending.busy}
                onClick={check}
              >
                {t('panel.models.checkNow')}
              </Button>
            )}
            {!readOnly && paired && (
              <Button size="sm" aria-label={named(label)} disabled={busy} onClick={() => setSetting(program)}>
                {label}
              </Button>
            )}
            {used && !readOnly && (
              <Button
                size="sm"
                variant="ghost"
                aria-label={named(t('panel.models.off'))}
                loading={ending.busy}
                disabled={checking.busy}
                onClick={turnOff}
              >
                {t('panel.models.off')}
              </Button>
            )}
          </span>
        }
      />
    )
  }

  return (
    <Section title={t('panel.models.title')} help={t('panel.models.help')} titleRef={title}>
      <Loaded reply={model}>
        {(now) => {
          const used = PROGRAMS.find((program) => now.on && program.id === now.program)
          const note = used && noteOf(used)
          const says = used ? t(`panel.models.says.${used.id}`) : ''
          return (
            <>
              <Panel>
                <Rows label={t('panel.models.title')}>
                  {PROGRAMS.map((program) => row(program, now))}
                  {now.on && !used && (
                    <Row
                      title={now.program}
                      detail={t('panel.models.at', { address: now.address })}
                      status={<Badge tone="success">{t('panel.models.used')}</Badge>}
                      actions={
                        !readOnly && (
                          <Button size="sm" variant="ghost" loading={ending.busy} onClick={turnOff}>
                            {t('panel.models.off')}
                          </Button>
                        )
                      }
                    />
                  )}
                </Rows>
              </Panel>
              {!paired && <p className="desktop-panel-hint">{t('panel.models.pairFirst')}</p>}
              {note && <p className="desktop-panel-hint">{t(note)}</p>}
              {used?.stated && !(now.tools && now.context > 0) && (
                <p className="desktop-panel-hint">{t('panel.models.stated.missing')}</p>
              )}
              <div role="status">
                {checking.busy && used && <p className="desktop-panel-hint">{t('panel.models.checking')}</p>}
                {found && used && <Checked found={found} name={says} />}
              </div>
              {setting && (
                <SetUp
                  program={setting}
                  now={now}
                  bridge={bridge}
                  onClose={() => setSetting(null)}
                  onSet={() => void wasSet()}
                />
              )}
            </>
          )
        }}
      </Loaded>
      <ActionError error={checking.error ?? ending.error} />
    </Section>
  )
}
