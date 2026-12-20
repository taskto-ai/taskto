import type { ServerSettingsImpact } from '../api'
import { type Key, useT } from '../i18n'
import { Notice } from '../ui/Notice'
import { isSettingName } from './serverSettings'

export const labelOf = (t: ReturnType<typeof useT>, name: string) =>
  isSettingName(name) ? t(`settings.server.names.${name}`) : name

export const needsAsk = (impact: ServerSettingsImpact) =>
  impact.over.length > 0 || impact.removals.length > 0 || impact.receipts.length > 0

export const shortens = (impact: ServerSettingsImpact) => impact.removals.length > 0 || impact.receipts.length > 0

export function ImpactBody({ impact, stale }: { impact: ServerSettingsImpact; stale: boolean }) {
  const t = useT()
  return (
    <div className="server-impact">
      {stale && <Notice tone="warning">{t('settings.server.impact.stale')}</Notice>}
      {impact.over.length > 0 && (
        <>
          <ul className="server-impact-list">
            {impact.over.map((o) => (
              <li key={`${o.setting}-${o.unit}`}>
                <strong>{labelOf(t, o.setting)}</strong>{' '}
                {t(`settings.server.impact.over.${o.unit}` as Key, { count: o.count, of: o.of })}
              </li>
            ))}
          </ul>
          <p className="server-impact-note">{t('settings.server.impact.overNote')}</p>
        </>
      )}
      {impact.removals.length > 0 && (
        <>
          <ul className="server-impact-list">
            {impact.removals.map((r) => (
              <li key={`${r.setting}-${r.unit}`}>
                <strong>{labelOf(t, r.setting)}</strong>{' '}
                {r.unit === 'accounts' ? (
                  t('settings.server.impact.accounts')
                ) : (
                  <>
                    {t(`settings.server.impact.removed.${r.unit}` as Key, { count: r.count })}{' '}
                    {t(`settings.server.impact.cleanup.${r.unit}` as Key)}
                  </>
                )}
              </li>
            ))}
          </ul>
          {impact.removals.some(
            (r) => r.unit !== 'accounts' && r.unit !== 'sessions' && r.unit !== 'access_tokens',
          ) && <p className="server-impact-note">{t('settings.server.impact.removalNote')}</p>}
          {impact.removals.some((r) => r.unit === 'sessions') && (
            <p className="server-impact-note">{t('settings.server.impact.sessionsNote')}</p>
          )}
          {impact.removals.some((r) => r.unit === 'access_tokens') && (
            <p className="server-impact-note">{t('settings.server.impact.tokensNote')}</p>
          )}
        </>
      )}
    </div>
  )
}
