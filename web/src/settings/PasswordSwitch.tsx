import { type FormEvent, useEffect, useRef, useState } from 'react'
import {
  ApiError,
  api,
  forLogin,
  type ServerSetting,
  type ServerSettings,
  type ServerSettingsSave,
  type SSOProviderList,
  serverSettingsPath,
  ssoProvidersPath,
} from '../api'
import { loadMethods, SsoButtons } from '../auth/AuthScreens'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Switch } from '../ui/Switch'
import { useReauth } from './ComputersTab'
import { Alert } from './parts'
import { refusalText } from './ServerEdit'
import { CHANGED_CODE } from './serverSettings'

const SIGN_IN_AGAIN = 'reauth_sign_in_required'
const SETTLE_LIMIT_MS = 8000

type Failure = { code?: string; reason?: string; text: string }

const failureOf = (e: unknown): Failure => ({
  code: e instanceof ApiError ? e.code : undefined,
  reason: e instanceof ApiError && typeof e.params?.reason === 'string' ? e.params.reason : undefined,
  text: refusalText(e),
})

const needsProviderSignIn = (f: Failure) =>
  f.code === SIGN_IN_AGAIN || (f.code === 'server_setting_invalid' && f.reason === 'provider_sign_in')

const refused = (e: unknown) => e instanceof ApiError && e.status < 500

const readCount = async (workspace: number) =>
  (await api<SSOProviderList>(ssoProvidersPath(workspace))).password_only_members

const here = () => window.location.pathname + window.location.search + window.location.hash

function SignInAgain() {
  const t = useT()
  const mounted = useMounted()
  const watchLogin = () => {
    const mine = sameLogin()
    return () => mine() && mounted.current
  }
  const methods = useLoad(loadMethods, [])
  if (methods.data === undefined) return methods.error ? <Alert error={methods.error} /> : null
  if (methods.data.sso.length === 0)
    return <p className="settings-muted">{t('settings.server.passwordSwitch.noneActive')}</p>
  return (
    <div className="server-password-signin">
      <p className="settings-muted">{t('settings.server.passwordSwitch.signInHint')}</p>
      <SsoButtons providers={methods.data.sso} next={here()} watch={watchLogin} />
    </div>
  )
}

export function PasswordSwitch({
  setting: s,
  workspace,
  session,
  locked,
  onBusy,
  onSaved,
  onCancel,
}: {
  setting: ServerSetting
  workspace: number
  session?: string
  locked: boolean
  onBusy: (busy: boolean) => void
  onSaved: (list: ServerSettings, saved: ServerSetting | undefined) => void
  onCancel: () => void
}) {
  const t = useT()
  const mounted = useMounted()
  const inflight = useRef(false)
  const reauth = useReauth()
  const [confirmDialog, confirm] = useConfirm()
  const [opened] = useState(s.value === 'true')
  const expected = useRef(s.value)
  const [off, setOff] = useState(opened)
  const [busy, setBusy] = useState(false)
  const [settling, setSettling] = useState(false)
  const [failure, setFailure] = useState<Failure | null>(null)
  const reading = useRef<AbortController | null>(null)

  useEffect(
    () => () => {
      reading.current?.abort()
    },
    [],
  )

  const settle = async (mine: () => boolean, wanted: string) => {
    const controller = new AbortController()
    reading.current = controller
    const limit = window.setTimeout(() => controller.abort(), SETTLE_LIMIT_MS)
    setSettling(true)
    try {
      const list = await api<ServerSettings>(serverSettingsPath(workspace), { signal: controller.signal })
      const found = list.settings.find((x) => x.name === s.name)
      if (!mine() || !mounted.current || found?.value !== wanted || found?.saved_ignored) return
      setFailure(null)
      onSaved(list, found)
    } catch {
      return
    } finally {
      window.clearTimeout(limit)
      if (reading.current === controller) reading.current = null
      if (mounted.current) setSettling(false)
    }
  }

  const send = async () => {
    if (inflight.current || locked || off === opened) return
    inflight.current = true
    const mine = sameLogin()
    const login = forLogin(session)
    let sent = false
    setFailure(null)
    try {
      if (off) {
        setBusy(true)
        onBusy(true)
        let count = await readCount(workspace)
        if (!mine() || !mounted.current) return
        setBusy(false)
        onBusy(false)
        for (;;) {
          const yes = await confirm({
            title: t('settings.server.passwordSwitch.confirmTitle'),
            body: (
              <div className="server-password-confirm">
                <p>{t('settings.server.passwordSwitch.confirmBody')}</p>
                <p className="server-password-count">{t('settings.server.passwordSwitch.members', { count })}</p>
              </div>
            ),
            confirmLabel: t('settings.server.passwordSwitch.confirmOff'),
            tone: 'danger',
          })
          if (!yes || !mine() || !mounted.current) return
          setBusy(true)
          onBusy(true)
          const latest = await readCount(workspace)
          if (!mine() || !mounted.current) return
          if (latest === count) break
          setBusy(false)
          onBusy(false)
          count = latest
        }
      }
      const { password, code } = reauth.take()
      const body: ServerSettingsSave = {
        changes: [{ name: s.name, value: String(off), expected: expected.current }],
        password,
        ...(code ? { code } : {}),
      }
      setBusy(true)
      onBusy(true)
      sent = true
      const list = await api<ServerSettings>(serverSettingsPath(workspace), {
        method: 'PATCH',
        body,
        headers: login,
      })
      if (mine() && mounted.current)
        onSaved(
          list,
          list.settings.find((x) => x.name === s.name),
        )
    } catch (e) {
      const current = e instanceof ApiError && e.code === CHANGED_CODE ? e.params?.current : undefined
      if (typeof current === 'string') expected.current = current
      if (mine() && mounted.current) setFailure(failureOf(e))
      if (sent && !refused(e) && mine() && mounted.current) await settle(mine, String(off))
    } finally {
      inflight.current = false
      onBusy(false)
      if (mounted.current) setBusy(false)
    }
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    void send()
  }

  const atSignIn = failure !== null && needsProviderSignIn(failure)
  const atPrompt = failure !== null && !atSignIn

  return (
    <>
      <form className="server-edit" onSubmit={submit} noValidate>
        <Switch
          label={t('settings.server.names.disable_password_login')}
          checked={off}
          disabled={busy}
          onChange={(e) => setOff(e.target.checked)}
        />
        <p className="settings-muted">
          {t(off ? 'settings.server.passwordSwitch.offHint' : 'settings.server.passwordSwitch.onHint')}
        </p>
        <div className="server-edit-prove">
          <p className="settings-muted">{t('settings.server.proveHint')}</p>
          {reauth.fields}
          <p className="settings-muted">{t('settings.server.passwordSwitch.noPasswordHint')}</p>
          {atPrompt && <Alert error={failure.text} />}
          {atSignIn && (
            <>
              <Alert error={failure.text} />
              <SignInAgain />
            </>
          )}
        </div>
        <div className="server-edit-actions">
          <Button type="submit" variant="primary" loading={busy} disabled={off === opened || locked}>
            {t('settings.server.save')}
          </Button>
          <Button type="button" variant="ghost" disabled={busy && !settling} onClick={onCancel}>
            {t('common.cancel')}
          </Button>
        </div>
      </form>
      {confirmDialog}
    </>
  )
}
