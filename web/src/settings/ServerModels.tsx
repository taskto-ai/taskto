import { useEffect, useRef } from 'react'
import {
  api,
  forAccount,
  type LocalmodelInfo,
  type ServerSetting,
  type ServerSettings,
  serverSettingsPath,
} from '../api'
import { pollSources } from '../apps/sourcesPolling'
import { has, type Key, t as translate, useFormat, useT } from '../i18n'
import { SessionEnded, sameLogin, sessionUser } from '../session'
import { MODEL_CHOICES } from './serverSettings'
import './ServerModels.css'
import { Details } from '../ui/Details'
import { Meter } from '../ui/Meter'

export const MODEL_REFRESH_SECONDS = 3

const STARTABLE = ['not_downloaded', 'failed']

export const infoOf = (m: ServerSetting, model: string): LocalmodelInfo | undefined =>
  m.models?.find((x) => x.model === model)

export const choicesOf = (m: ServerSetting): string[] => {
  const known = MODEL_CHOICES[m.name] ?? []
  const listed = (m.models ?? []).map((x) => x.model).filter((x) => !known.includes(x))
  return [...known, ...listed, 'off']
}

export const startsDownload = (m: ServerSetting, model: string): boolean => {
  const state = infoOf(m, model)?.state
  return state !== undefined && STARTABLE.includes(state)
}

export const firstSave = (m: ServerSetting, draft: string): boolean =>
  m.models !== undefined && m.source === 'default' && startsDownload(m, draft)

export const isDownloading = (list: readonly ServerSetting[]): boolean =>
  list.some((s) => s.models?.some((x) => x.state === 'downloading'))

export const chosenNotReady = (m: ServerSetting | undefined): boolean => {
  const state = m ? infoOf(m, m.value)?.state : undefined
  return state !== undefined && state !== 'ready' && state !== 'unavailable'
}

function useStateText() {
  const t = useT()
  const f = useFormat()
  return (info: LocalmodelInfo): string => {
    if (info.state === 'downloading')
      return t('settings.server.model.state.downloading', {
        percent: f.number(Math.round((info.progress ?? 0) * 100) / 100, { style: 'percent' }),
      })
    const key = `settings.server.model.state.${info.state}`
    return has(key) ? translate(key as Key) : info.state
  }
}

const modelName = (model: string): string => {
  const key = `settings.server.model.name.${model}`
  return has(key) ? translate(key as Key) : model
}

const modelDescription = (model: string): string => {
  const key = `settings.server.model.description.${model}`
  const name = modelName(model)
  return has(key) ? translate(key as Key, { name }) : name
}

function reasonOf(t: ReturnType<typeof useT>, info: LocalmodelInfo): string | null {
  if (info.state !== 'unavailable' && info.state !== 'failed') return null
  const key = `errors.${info.error_code}`
  if (info.error_code && has(key)) return t(key as Key, info.error_params)
  return info.state === 'unavailable'
    ? t('settings.server.model.unavailableReason', { name: modelName(info.model) })
    : null
}

export function ModelRows({ setting: m, show }: { setting: ServerSetting; show?: (info: LocalmodelInfo) => boolean }) {
  const t = useT()
  const f = useFormat()
  const stateText = useStateText()
  const rows = (m.models ?? []).filter((x) => show === undefined || show(x))
  if (rows.length === 0) return null
  return (
    <ul className="server-models">
      {rows.map((info) => {
        const reason = reasonOf(t, info)
        return (
          <li key={info.model} className="server-model">
            <span className="server-model-line">
              <span className="server-model-name">{modelDescription(info.model)}</span>
              <Details
                className="server-model-state"
                items={[info.size_bytes > 0 && f.bytes(info.size_bytes), stateText(info)]}
              />
            </span>
            {info.state === 'downloading' && (
              <Meter
                steady
                value={info.progress ?? 0}
                max={1}
                label={t('settings.server.model.progress', { name: modelName(info.model) })}
              />
            )}
            {reason && <span className="settings-muted">{reason}</span>}
          </li>
        )
      })}
    </ul>
  )
}

export function ModelValue({ setting: s }: { setting: ServerSetting }) {
  const t = useT()
  const running = (info: LocalmodelInfo) => info.state === 'downloading'
  if (s.value === 'off')
    return (
      <>
        {t('settings.server.model.off')}
        <ModelRows setting={s} show={running} />
      </>
    )
  if (!infoOf(s, s.value))
    return (
      <>
        <code className="server-setting-text">{s.value}</code>
        <ModelRows setting={s} show={running} />
      </>
    )
  return <ModelRows setting={s} show={(info) => info.model === s.value || running(info)} />
}

export function useOptionLabel() {
  const t = useT()
  const f = useFormat()
  const stateText = useStateText()
  return (model: string, info: LocalmodelInfo | undefined): string => {
    if (model === 'off') return t('settings.server.model.off')
    if (!info) return model
    const name = modelDescription(model)
    if (info.size_bytes > 0)
      return t('settings.server.model.optionSized', {
        name,
        size: f.bytes(info.size_bytes),
        state: stateText(info),
      })
    return t('settings.server.model.option', { name, state: stateText(info) })
  }
}

export function ModelNote({ setting: m, draft }: { setting: ServerSetting; draft: string }) {
  const t = useT()
  const f = useFormat()
  if (draft === 'off') return <p className="settings-muted">{t('settings.server.model.offNote')}</p>
  const info = infoOf(m, draft)
  if (!info) return null
  const name = modelName(draft)
  if (draft === m.value && !firstSave(m, draft)) {
    if (info.state === 'failed')
      return <p className="settings-muted">{t('settings.server.model.failedNote', { name })}</p>
    if (info.state === 'not_downloaded') return null
  }
  if (STARTABLE.includes(info.state))
    return (
      <p className="settings-muted">
        {t('settings.server.model.willDownload', { name, size: f.bytes(info.size_bytes) })}
      </p>
    )
  if (info.state === 'downloading')
    return <p className="settings-muted">{t('settings.server.model.alreadyDownloading', { name })}</p>
  return null
}

export type Polled = { workspace: number; models: Record<string, LocalmodelInfo[]> }

export function useModelRefresh({
  workspace,
  on,
  generation,
  onRefreshed,
}: {
  workspace: number
  on: boolean
  generation: { readonly current: number }
  onRefreshed: (polled: Polled) => void
}) {
  const latest = useRef({ onRefreshed, generation })
  latest.current = { onRefreshed, generation }
  useEffect(() => {
    if (!on) return
    return pollSources({
      seconds: MODEL_REFRESH_SECONDS,
      load: async () => {
        const mine = sameLogin()
        const at = latest.current.generation.current
        const user = sessionUser()
        const answer = await api<ServerSettings>(serverSettingsPath(workspace), {
          ...(user !== null ? { headers: forAccount(user) } : {}),
        })
        if (!mine()) throw new SessionEnded()
        return [{ at, answer }]
      },
      apply: (messages) => {
        const message = messages[0] as { at: number; answer: ServerSettings }
        if (message.at !== latest.current.generation.current) return
        const models: Record<string, LocalmodelInfo[]> = {}
        for (const s of message.answer.settings) if (s.models) models[s.name] = s.models
        latest.current.onRefreshed({ workspace, models })
      },
      refused: () => undefined,
    })
  }, [on, workspace])
}
