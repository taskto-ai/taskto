import { type FormEvent, useEffect, useState } from 'react'
import { api, type Workspace } from '../api'
import { DEFAULT_LOCALE, LOCALES, localeName, setPreferences, t as translate, useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameSession } from '../session'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import { ComputersSwitchPanel } from './ComputersSwitch'
import { PublicLinksPanel } from './PublicLinks'
import { Alert, FormActions, SettingsTab, useAction } from './parts'

export function GeneralTab({
  workspace,
  user,
  computers,
  operator,
}: {
  workspace: Workspace
  user: number
  computers: boolean
  operator: boolean
}) {
  const t = useT()
  const [locale, setLocale] = useState(workspace.locale || DEFAULT_LOCALE)
  useEffect(() => setLocale(workspace.locale || DEFAULT_LOCALE), [workspace.locale])
  const { busy, error, run } = useAction()
  const mounted = useMounted()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const body = { locale: locale === DEFAULT_LOCALE ? '' : locale }
    const session = sameSession()
    const ok = await run(() => api(`/api/workspaces/${workspace.id}`, { method: 'PATCH', body }))
    if (ok) {
      await setPreferences({ workspace: body.locale })
      if (!session() || !mounted.current) return
      toast({ message: translate('settings.general.saved'), tone: 'success' })
    }
  }
  return (
    <SettingsTab
      title={t('settings.tabs.general')}
      help={t(computers ? 'settings.help.generalComputers' : 'settings.help.general')}
    >
      <Panel padded>
        <form className="settings-form" onSubmit={submit}>
          <Field label={t('settings.general.language')} hint={t('settings.general.languageHelp')}>
            <Select value={locale} onChange={(e) => setLocale(e.target.value)}>
              {LOCALES.map((tag) => (
                <option key={tag} value={tag} lang={tag}>
                  {localeName(tag)}
                </option>
              ))}
            </Select>
          </Field>
          <Alert error={error} />
          <FormActions>
            <Button type="submit" variant="primary" loading={busy}>
              {t('settings.general.save')}
            </Button>
          </FormActions>
        </form>
      </Panel>
      <PublicLinksPanel workspace={workspace.id} operator={operator} />
      {computers && <ComputersSwitchPanel workspace={workspace.id} user={user} />}
    </SettingsTab>
  )
}
