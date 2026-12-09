import { type FormEvent, useState } from 'react'
import { api, codeText, type SpeechStatus, speechPath } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sameSession } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import { Alert, FormActions, Loading, Section, SettingsTab, useAction } from './parts'

export function VoiceTab({ workspace }: { workspace: number }) {
  const t = useT()
  const status = useLoad(() => api<SpeechStatus>(speechPath(workspace)), [workspace])
  return (
    <SettingsTab title={t('settings.tabs.voice')} help={t('settings.voice.intro')}>
      <Alert error={status.error} />
      {!status.data && !status.error && <Loading />}
      {status.data && <VoiceForm key={workspace} workspace={workspace} initial={status.data} />}
    </SettingsTab>
  )
}

function VoiceForm({ workspace, initial }: { workspace: number; initial: SpeechStatus }) {
  const t = useT()
  const [status, setStatus] = useState(initial)
  const s = status.settings
  const [engine, setEngine] = useState(s.engine)
  const [baseURL, setBaseURL] = useState(s.api.base_url)
  const [model, setModel] = useState(s.api.model)
  const [voice, setVoice] = useState(s.api.voice)
  const [key, setKey] = useState('')
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const changed =
    engine !== s.engine ||
    baseURL.trim() !== s.api.base_url ||
    model.trim() !== s.api.model ||
    voice.trim() !== s.api.voice ||
    !!key.trim()
  const save = async (body: object) => {
    let saved: SpeechStatus | undefined
    const ok = await action.run(async () => {
      saved = await api<SpeechStatus>(speechPath(workspace), { method: 'PATCH', body })
    })
    if (!ok || !saved) return
    toast({ message: t('settings.general.saved'), tone: 'success' })
    const next = saved.settings
    setStatus(saved)
    setEngine((current) => (current === engine ? next.engine : current))
    setBaseURL((current) => (current === baseURL ? next.api.base_url : current))
    setModel((current) => (current === model ? next.api.model : current))
    setVoice((current) => (current === voice ? next.api.voice : current))
    setKey((current) => (current === key ? '' : current))
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const part: Record<string, string> = {}
    if (baseURL.trim() !== s.api.base_url) part.base_url = baseURL.trim()
    if (model.trim() !== s.api.model) part.model = model.trim()
    if (voice.trim() !== s.api.voice) part.voice = voice.trim()
    if (key.trim()) part.api_key = key.trim()
    const change = {
      ...(engine !== s.engine ? { engine } : {}),
      ...(Object.keys(part).length ? { api: part } : {}),
    }
    if (!action.busy && Object.keys(change).length) void save(change)
  }
  return (
    <>
      <Panel padded className="settings-panel-body">
        <p className="settings-text">{status.engine ? t('settings.voice.enabled') : t('settings.voice.off')}</p>
        {status.reason && (
          <p className="settings-muted">{codeText(status.reason_code, status.reason_params, status.reason)}</p>
        )}
      </Panel>
      <Section title={t('settings.voice.settings')}>
        <Panel padded>
          <form className="settings-form" onSubmit={submit} aria-label={t('settings.voice.settings')}>
            <Field label={t('settings.voice.engine')}>
              <Select value={engine} onChange={(e) => setEngine(e.target.value)}>
                <option value="off">{t('settings.voice.offOption')}</option>
                <option value="local">{t('settings.voice.localOption')}</option>
                <option value="api">{t('settings.voice.apiOption')}</option>
              </Select>
            </Field>
            {engine === 'api' && (
              <fieldset className="settings-fieldset">
                <legend>{t('settings.dictation.hosted')}</legend>
                <p className="settings-muted">{t('settings.voice.hostedNote')}</p>
                <Field label={t('settings.actions.baseUrl')}>
                  <Input value={baseURL} onChange={(e) => setBaseURL(e.target.value)} />
                </Field>
                <Field label={t('settings.actions.model')}>
                  <Input value={model} onChange={(e) => setModel(e.target.value)} />
                </Field>
                <Field label={t('settings.voice.voice')}>
                  <Input value={voice} onChange={(e) => setVoice(e.target.value)} />
                </Field>
                <Field label={t('settings.actions.apiKey')}>
                  <Input
                    type="password"
                    autoComplete="off"
                    value={key}
                    onChange={(e) => setKey(e.target.value)}
                    placeholder={
                      s.api.api_key === 'set'
                        ? t('settings.dictation.keySetPlaceholder')
                        : t('settings.dictation.keyNotSetPlaceholder')
                    }
                  />
                </Field>
                {s.api.api_key === 'set' && (
                  <FormActions>
                    <Button
                      variant="ghost"
                      disabled={action.busy}
                      onClick={async () => {
                        const same = sameSession()
                        if (
                          await confirm({
                            title: t('settings.dictation.removeKeyQuestion'),
                            body: t('settings.dictation.removeKeyBody'),
                            confirmLabel: t('settings.dictation.removeKey'),
                            tone: 'danger',
                          })
                        )
                          if (same()) save({ api: { api_key: null } })
                      }}
                    >
                      {t('settings.dictation.removeKey')}
                    </Button>
                  </FormActions>
                )}
              </fieldset>
            )}
            <Alert error={action.error} />
            <FormActions>
              <Button
                type="submit"
                variant="primary"
                loading={action.busy}
                disabled={!changed}
                title={!changed ? t('settings.general.noChanges') : undefined}
              >
                {t('settings.actions.save')}
              </Button>
              {!changed && <span className="settings-muted">{t('settings.general.noChanges')}</span>}
            </FormActions>
          </form>
        </Panel>
      </Section>
      {confirmDialog}
    </>
  )
}
