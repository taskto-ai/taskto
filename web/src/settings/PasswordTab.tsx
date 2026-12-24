import { type FormEvent, useState } from 'react'
import { api, type Me } from '../api'
import { useT } from '../i18n'
import { Link, useNavigate } from '../router'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { toast } from '../ui/Toast'
import { Alert, FormActions, MoreAbout, Section, SettingsTab, useAction } from './parts'
import { TwoFactorPanel } from './TwoFactorPanel'

const empty = { current: '', next: '', again: '' }

export function PasswordTab({ me, workspace }: { me: Me; workspace: number }) {
  const t = useT()
  const [form, setForm] = useState(empty)
  const action = useAction()
  const navigate = useNavigate()
  const set = (key: keyof typeof form) => (e: { target: { value: string } }) => {
    setForm((f) => ({ ...f, [key]: e.target.value }))
  }
  const tokens = (text: React.ReactNode) => <Link href={`/w/${workspace}/settings/tokens`}>{text}</Link>
  const canEnrol = me.has_password && me.password_login
  const mismatch = form.again !== '' && form.next !== form.again

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (form.next !== form.again) return
    const ok = await action.run(() =>
      api('/api/me/password', {
        method: 'POST',
        body: { current_password: form.current, new_password: form.next },
      }),
    )
    if (ok) {
      setForm(empty)
      toast({
        message: t('settings.password.changed'),
        tone: 'success',
        action: {
          label: t('settings.tabs.tokens'),
          onClick: () => navigate(`/w/${workspace}/settings/tokens`),
        },
      })
    }
  }

  return (
    <SettingsTab title={t('settings.tabs.password')} help={t('settings.help.password')}>
      <Section title={t('settings.password.title')}>
        {!me.has_password ? (
          <Panel plain>
            <p className="settings-text">
              {t(me.password_login ? 'settings.password.noPassword' : 'settings.password.disabled')}
            </p>
          </Panel>
        ) : (
          <Panel plain className="settings-panel-body">
            {!me.password_login && <p className="settings-text">{t('settings.password.signInOff')}</p>}
            <form className="settings-form" onSubmit={submit}>
              <Field label={t('settings.password.current')} required>
                <Input type="password" value={form.current} onChange={set('current')} autoComplete="current-password" />
              </Field>
              <Field label={t('settings.password.new')} hint={t('settings.password.hint')} required>
                <Input
                  type="password"
                  value={form.next}
                  onChange={set('next')}
                  minLength={12}
                  autoComplete="new-password"
                />
              </Field>
              <Field
                label={t('settings.password.again')}
                error={mismatch ? t('settings.password.mismatch') : undefined}
                required
              >
                <Input type="password" value={form.again} onChange={set('again')} autoComplete="new-password" />
              </Field>
              <Alert error={action.error} />
              <FormActions>
                <Button type="submit" variant="primary" loading={action.busy} disabled={mismatch}>
                  {t('settings.password.change')}
                </Button>
              </FormActions>
              <p className="settings-muted">{t.rich('settings.password.intro', { tokens })}</p>
            </form>
            {me.password_login && (
              <MoreAbout label={t('settings.password.forgot')}>
                <p>
                  {t('settings.password.recovery')}{' '}
                  <a
                    href="https://github.com/taskto-ai/taskto/blob/main/docs/install.md#locked-out"
                    target="_blank"
                    rel="noreferrer"
                  >
                    {t('settings.password.recoveryGuide')}
                  </a>
                </p>
              </MoreAbout>
            )}
          </Panel>
        )}
      </Section>
      <TwoFactorPanel allowStart={canEnrol} />
    </SettingsTab>
  )
}
