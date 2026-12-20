import { useRef } from 'react'
import { api, type UploadScanMode, type UploadScanSetting, uploadScanPath } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sameSession } from '../session'
import { Field } from '../ui/Field'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import { Alert, Loading, Section, useAction } from './parts'

const MODES: UploadScanMode[] = ['off', 'warn', 'block']

export function UploadScanPanel({ workspace }: { workspace: number }) {
  const t = useT()
  const state = useLoad(() => api<UploadScanSetting>(uploadScanPath(workspace)), [workspace])
  const action = useAction()
  const shown = useRef(workspace)
  shown.current = workspace
  const modeName = (mode: UploadScanMode) =>
    mode === 'off'
      ? t('settings.general.uploadScan.modeOff')
      : mode === 'warn'
        ? t('settings.general.uploadScan.modeWarn')
        : t('settings.general.uploadScan.modeBlock')
  const set = async (mode: UploadScanMode) => {
    const same = sameSession()
    const changed = await action.run(() => api(uploadScanPath(workspace), { method: 'PUT', body: { mode } }))
    if (!changed || !same() || shown.current !== workspace) return
    toast({ message: t('settings.general.uploadScan.saved', { mode: modeName(mode) }), tone: 'success' })
    state.reload()
  }
  return (
    <Section title={t('settings.general.uploadScan.title')} help={t('settings.general.uploadScan.help')}>
      <Alert error={state.error ?? action.error} />
      {!state.data && !state.error && <Loading lines={1} />}
      {state.data && (
        <Field label={t('settings.general.uploadScan.label')}>
          <Select
            value={state.data.mode}
            disabled={action.busy || state.loading === true}
            onChange={(e) => set(e.target.value as UploadScanMode)}
          >
            {MODES.map((mode) => (
              <option key={mode} value={mode}>
                {t(`settings.general.uploadScan.${mode}`)}
              </option>
            ))}
          </Select>
        </Field>
      )}
    </Section>
  )
}
