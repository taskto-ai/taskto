import type { ServerSetting } from '../api'
import { type Key, useFormat, useT } from '../i18n'
import { ModelValue } from './ServerModels'
import {
  binarySize,
  blankWord,
  CHOICES,
  EGRESS_VALUE_SETTINGS,
  egressWords,
  PASSWORD_SWITCH,
  parseSize,
  valueKind,
  WORDED,
} from './serverSettings'

export function useSizeText(): (bytes: number) => string {
  const t = useT()
  const f = useFormat()
  return (bytes) => {
    const { amount, unit } = binarySize(bytes)
    const value = f.number(amount, { maximumFractionDigits: unit === 'B' ? 0 : 2 })
    return t(`settings.server.size.${unit}` as Key, { value })
  }
}

const hasNoEntries = (value: string) => value.split(',').every((e) => e.trim() === '')

export const isBlank = (s: ServerSetting): boolean =>
  s.value === '' || (s.name === 'trusted_proxies' && hasNoEntries(s.value))

export function useValueWords(): (s: ServerSetting) => string | null {
  const t = useT()
  const f = useFormat()
  const size = useSizeText()
  return (s) => {
    if (s.secret) return t(s.value === 'set' ? 'settings.server.value.set' : 'settings.server.value.notSet')
    if (valueKind(s.name) === 'model') return null
    if (isBlank(s)) return t(`settings.server.words.${blankWord(s.name)}`)
    const kind = valueKind(s.name)
    if (kind === 'size') {
      const bytes = parseSize(s.value)
      if (bytes !== null) return size(bytes)
      if (s.name === 'search_vector_cache' && s.value === 'off') return t('settings.server.value.off')
    }
    if (kind === 'days') {
      if (s.value === 'off')
        return t(s.name === 'access_token_max_days' ? 'settings.server.value.off' : 'settings.server.value.forever')
      if (/^\d+$/.test(s.value)) return f.number(Number(s.value), { style: 'unit', unit: 'day', unitDisplay: 'long' })
    }
    if (kind === 'count') {
      if (s.value === 'off') return t('settings.server.value.noLimit')
      if (/^\d+$/.test(s.value)) return f.number(Number(s.value))
    }
    if (kind === 'minutes') {
      if (s.value === 'off') return t('settings.server.value.off')
      if (/^\d+$/.test(s.value)) {
        const minutes = Number(s.value)
        const [value, unit] =
          minutes % 1440 === 0
            ? [minutes / 1440, 'day']
            : minutes % 60 === 0
              ? [minutes / 60, 'hour']
              : [minutes, 'minute']
        return f.number(value, { style: 'unit', unit, unitDisplay: 'long' })
      }
    }
    if (WORDED[s.name]?.includes(s.value)) return t(`settings.server.worded.${s.name}.${s.value}` as Key)
    if (kind === 'choice' && CHOICES[s.name]?.includes(s.value)) return t(`settings.server.choice.${s.value}` as Key)
    if (kind === 'switch' && (s.value === 'true' || s.value === 'false')) {
      const on = s.name === PASSWORD_SWITCH ? s.value === 'false' : s.value === 'true'
      return t(on ? 'settings.server.value.on' : 'settings.server.value.off')
    }
    if (EGRESS_VALUE_SETTINGS.includes(s.name)) {
      const egress = egressWords(s.value)
      if (egress?.kind === 'any') return t('settings.server.egress.any')
      if (egress?.kind === 'public') return t('settings.server.egress.public')
      if (egress?.kind === 'publicAnd') return t('settings.server.egress.publicAnd', { list: f.list(egress.others) })
      if (egress?.kind === 'only') return t('settings.server.egress.only', { list: f.list(egress.entries) })
    }
    return null
  }
}

export function DefaultValue({ setting: s }: { setting: ServerSetting }) {
  const words = useValueWords()
  const t = useT()
  if (s.default === undefined) return null
  const standard = { ...s, value: s.default }
  if (valueKind(s.name) === 'model') return <>{s.default === 'off' ? t('settings.server.model.off') : s.default}</>
  return <>{words(standard) ?? s.default}</>
}

export function Value({ setting: s }: { setting: ServerSetting }) {
  const words = useValueWords()
  if (!s.secret && valueKind(s.name) === 'model') return <ModelValue setting={s} />
  const text = words(s)
  if (text !== null) return <>{text}</>
  return <code className="server-setting-text">{s.value}</code>
}
