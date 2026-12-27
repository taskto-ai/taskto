import { useEffect, useRef, useState } from 'react'
import { api, type DesktopAccount, type DesktopReturn, errorText, forAccount, type Me } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { AuthLayout } from './AuthLayout'
import { StartingScreen } from './AuthScreens'
import { type DesktopProof, desktopRequestOf, returnsToTheApp, takeDesktopProof } from './desktopHandOff'

export function DesktopApprovePage({ me, onLogout }: { me: Me; onLogout: () => void }) {
  const t = useT()
  const [request] = useState(() => desktopRequestOf(window.location.hash))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  if (!request) {
    return (
      <AuthLayout title={t('auth.desktop.approveTitle')}>
        <Notice tone="danger">{t('auth.desktop.badRequest')}</Notice>
      </AuthLayout>
    )
  }
  const decide = async (allow: boolean) => {
    if (busy) return
    setBusy(true)
    setError(null)
    try {
      const { redirect } = await api<DesktopReturn>('/api/desktop/sign-in/approve', {
        method: 'POST',
        headers: forAccount(me.user.id),
        body: { ...request, allow },
      })
      if (returnsToTheApp(redirect, request)) return window.location.replace(redirect)
      setError(t('auth.desktop.badRequest'))
    } catch (e) {
      setError(errorText(e))
    }
    setBusy(false)
  }
  return (
    <AuthLayout
      title={t('auth.desktop.approveTitle')}
      help={<p>{t('auth.desktop.approveIntro', { name: me.user.name, email: me.user.email })}</p>}
    >
      <div className="ui-auth-stack">
        <Notice tone="warning">{t('auth.desktop.approveWarning')}</Notice>
        {error && <Notice tone="danger">{error}</Notice>}
        <Button variant="primary" loading={busy} onClick={() => void decide(true)}>
          {t('auth.desktop.approve')}
        </Button>
        <Button disabled={busy} onClick={() => void decide(false)}>
          {t('common.cancel')}
        </Button>
        <Button variant="ghost" disabled={busy} onClick={onLogout}>
          {t('auth.desktop.otherAccount')}
        </Button>
      </div>
    </AuthLayout>
  )
}

export function DesktopExchangePage({ proof, onDone }: { proof: DesktopProof | null; onDone: (me: Me) => void }) {
  const [current, setCurrent] = useState(proof)
  useEffect(() => {
    const again = () => {
      if (window.location.hash) setCurrent(takeDesktopProof())
    }
    window.addEventListener('hashchange', again)
    return () => window.removeEventListener('hashchange', again)
  }, [])
  if (!current) return <ExchangeRefused />
  return <Exchange key={current.code} proof={current} onDone={onDone} />
}

const leave = () => window.location.replace('/')

function ExchangeRefused({ error }: { error?: string }) {
  const t = useT()
  return (
    <AuthLayout title={t('auth.desktop.exchangeTitle')}>
      <div className="ui-auth-stack">
        <Notice tone="danger">{error ?? t('errors.desktop_sign_in_invalid')}</Notice>
        <Button variant="primary" onClick={leave}>
          {t('auth.desktop.leave')}
        </Button>
      </div>
    </AuthLayout>
  )
}

function Exchange({ proof, onDone }: { proof: DesktopProof; onDone: (me: Me) => void }) {
  const t = useT()
  const account = useLoad(
    () => api<DesktopAccount>('/api/desktop/sign-in/check', { method: 'POST', body: proof }),
    [proof],
  )
  const [busy, setBusy] = useState(false)
  const [refused, setRefused] = useState<string | null>(null)
  const inFlight = useRef(false)
  const failed = refused ?? account.error
  if (failed) return <ExchangeRefused error={failed} />
  if (!account.data) return <StartingScreen />
  const { name, email, current_email: leaving } = account.data
  const signIn = async () => {
    if (inFlight.current) return
    inFlight.current = true
    setBusy(true)
    try {
      onDone(await api<Me>('/api/desktop/sign-in/exchange', { method: 'POST', body: proof }))
    } catch (e) {
      setRefused(errorText(e))
    }
  }
  return (
    <AuthLayout
      title={t('auth.desktop.exchangeTitle')}
      help={<p>{t('auth.desktop.exchangeIntro', { name, email })}</p>}
    >
      <div className="ui-auth-stack">
        {leaving && leaving !== email && (
          <Notice tone="warning">{t('auth.desktop.replaces', { email: leaving })}</Notice>
        )}
        <p>{t('auth.desktop.exchangeWarning')}</p>
        <Button variant="primary" loading={busy} onClick={() => void signIn()}>
          {t('auth.desktop.exchange', { email })}
        </Button>
        <Button disabled={busy} onClick={leave}>
          {t('common.cancel')}
        </Button>
      </div>
    </AuthLayout>
  )
}

export function DesktopDoneScreen() {
  const t = useT()
  return <AuthLayout title={t('auth.desktop.doneTitle')} help={<p>{t('auth.desktop.doneBody')}</p>} />
}
