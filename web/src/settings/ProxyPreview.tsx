import { useRef, useState } from 'react'
import { api, proxyPreviewPath, type ServerSettingsProxyPreview } from '../api'
import { type Key, useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameLogin } from '../session'
import { Notice } from '../ui/Notice'

export type ProxyCheck = { value: string; forClear: boolean; preview: ServerSettingsProxyPreview; mine: () => boolean }

const FORWARDED = ['ignored', 'read', 'unusable'] as const

export const unusableChain = (check: ProxyCheck | null) => check?.preview.forwarded === 'unusable'

export function useProxyCheck(workspace: number, onRefused: (e: unknown) => void) {
  const mounted = useMounted()
  const [check, setCheck] = useState<ProxyCheck | null>(null)
  const [checking, setChecking] = useState(false)
  const epoch = useRef(0)

  const run = async (value: string, forClear: boolean) => {
    const mine = sameLogin()
    const at = ++epoch.current
    const current = () => mine() && mounted.current && at === epoch.current
    setChecking(true)
    setCheck(null)
    try {
      const preview = await api<ServerSettingsProxyPreview>(proxyPreviewPath(workspace), {
        method: 'POST',
        body: { value },
      })
      if (current()) setCheck({ value, forClear, preview, mine })
    } catch (e) {
      if (current()) onRefused(e)
    } finally {
      if (mounted.current && at === epoch.current) setChecking(false)
    }
  }
  const forget = () => {
    epoch.current++
    setCheck(null)
    setChecking(false)
  }
  return { check, checking, run, forget }
}

export function ProxyResult({ check }: { check: ProxyCheck }) {
  const t = useT()
  const { preview } = check
  const how = (FORWARDED as readonly string[]).includes(preview.forwarded) ? preview.forwarded : 'unusable'
  const unusable = how === 'unusable'
  return (
    <Notice tone={unusable ? 'danger' : 'info'} title={t('settings.server.proxies.title')}>
      <dl className="server-proxy-facts">
        <dt>{t('settings.server.proxies.address')}</dt>
        <dd>
          <code>{preview.address}</code>
        </dd>
        <dt>{t('settings.server.proxies.current')}</dt>
        <dd>
          <code>{preview.current_address}</code>
        </dd>
        <dt>{t('settings.server.proxies.peer')}</dt>
        <dd>
          <code>{preview.peer}</code>
        </dd>
      </dl>
      <p>{t(`settings.server.proxies.forwarded.${how}` as Key)}</p>
    </Notice>
  )
}
