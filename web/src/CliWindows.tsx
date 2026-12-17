import './CliWindows.css'
import { useEffect } from 'react'
import { CLI_PRODUCTS, type CliLimit, type QueueCli } from './api'
import { type Key, type T, t as translate, useFormat, useT } from './i18n'
import type { Loaded } from './load'
import { Details } from './ui/Details'
import { Meter } from './ui/Meter'

export function useUsageRefresh({ loading, reload }: Pick<Loaded<unknown>, 'loading' | 'reload'>, enabled = true) {
  useEffect(() => {
    if (!enabled || loading) return
    const refresh = () => {
      if (!document.hidden) reload()
    }
    const interval = window.setInterval(refresh, 30000)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.clearInterval(interval)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [enabled, loading, reload])
}

export function currentWindows(limits: CliLimit[], fallback: string | null) {
  const now = Date.now()
  return limits.filter((l) => {
    if (l.resets_at) return Date.parse(l.resets_at) > now
    const age = now - Date.parse(l.observed_at ?? fallback ?? '')
    return age >= -300_000 && age < 3_600_000
  })
}

export function usedPercent(l: CliLimit) {
  return typeof l.used_percent === 'number' ? Math.min(100, Math.max(0, l.used_percent)) : undefined
}

export function usedText(t: T, f: ReturnType<typeof useFormat>, used: number) {
  return t('settings.cliAccounts.limits.used', {
    percent: f.number((used < 100 ? Math.min(used, 99.99) : used) / 100, {
      style: 'percent',
      maximumFractionDigits: used > 99 && used < 100 ? 2 : 0,
    }),
  })
}

const WINDOWS: Record<string, Key> = {
  five_hour: 'settings.cliAccounts.limits.fiveHour',
  seven_day: 'settings.cliAccounts.limits.weekly',
  seven_day_opus: 'settings.cliAccounts.limits.weeklyOpus',
  seven_day_sonnet: 'settings.cliAccounts.limits.weeklySonnet',
  'gemini-weekly': 'settings.cliAccounts.limits.weeklyGemini',
}

function minutes(m: number): string {
  if (m % 10080 === 0) return translate('settings.cliAccounts.limits.weeks', { count: m / 10080 })
  if (m % 1440 === 0) return translate('settings.cliAccounts.limits.days', { count: m / 1440 })
  if (m % 60 === 0) return translate('settings.cliAccounts.limits.hours', { count: m / 60 })
  return translate('settings.cliAccounts.limits.minutes', { count: m })
}

export function windowLabel(l: CliLimit): string {
  if (WINDOWS[l.window]) return translate(WINDOWS[l.window])
  if (l.window_minutes && l.window_minutes > 0) return minutes(l.window_minutes)
  return translate('settings.cliAccounts.limits.limit')
}

export function CliWindows({ account: a, named = false }: { account: QueueCli; named?: boolean }) {
  const t = useT()
  const f = useFormat()
  const limits = currentWindows(a.limits ?? [], null)
  if (!limits.length) return null
  const name = CLI_PRODUCTS[a.cli]
  const title = a.label
    ? t('settings.cliAccounts.accountLabeled', { name, label: a.label })
    : a.number && a.number > 1
      ? t('settings.cliAccounts.accountNumber', { name, number: a.number })
      : name
  return (
    <span className="ui-cli-windows">
      {named && <strong>{title}</strong>}
      {limits.map((l) => {
        const label = windowLabel(l)
        const used = usedPercent(l)
        return (
          <span key={l.window}>
            <Details
              items={[
                label,
                l.plan && t('settings.cliAccounts.limits.plan', { plan: l.plan }),
                used !== undefined && usedText(t, f, used),
                (l.status === 'rejected' || used === 100) && t('settings.cliAccounts.limits.reached'),
                l.resets_at
                  ? t('settings.cliAccounts.limits.resets', { time: f.dateTime(l.resets_at) })
                  : t('settings.cliAccounts.limits.unknownReset'),
                l.observed_at && t('settings.cliAccounts.limits.asOf', { time: f.dateTime(l.observed_at) }),
              ]}
            />
            {used !== undefined && (
              <Meter value={used} max={100} label={t('settings.cliAccounts.limits.usedNamed', { name: label })} />
            )}
          </span>
        )
      })}
    </span>
  )
}
