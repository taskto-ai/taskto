import { type FormEvent, useEffect, useState } from 'react'
import { ApiError, api, WORKSPACE_RENAMED, type Workspace } from '../api'
import { DEFAULT_LOCALE, LOCALES, localeName, setPreferences, t as translate, useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameSession } from '../session'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import { ComputersSwitchPanel } from './ComputersSwitch'
import { PublicLinksPanel } from './PublicLinks'
import { Alert, FormActions, SettingsTab, useAction } from './parts'
import { TwoFactorRequirementPanel } from './TwoFactorRequirement'
import { UploadScanPanel } from './UploadScan'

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
  const [form, setForm] = useState({
    name: workspace.name,
    nameBase: workspace.name,
    locale: workspace.locale || DEFAULT_LOCALE,
    localeBase: workspace.locale || DEFAULT_LOCALE,
  })
  const [conflict, setConflict] = useState<string | null>(null)
  useEffect(() => {
    setForm((f) => (f.name === f.nameBase ? { ...f, name: workspace.name, nameBase: workspace.name } : f))
  }, [workspace.name])
  useEffect(() => {
    const current = workspace.locale || DEFAULT_LOCALE
    setForm((f) => (f.locale === f.localeBase ? { ...f, locale: current, localeBase: current } : f))
  }, [workspace.locale])
  const { busy, error, run } = useAction()
  const mounted = useMounted()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const body = {
      ...(form.locale !== form.localeBase ? { locale: form.locale === DEFAULT_LOCALE ? '' : form.locale } : {}),
      ...(form.name.trim() !== form.nameBase ? { name: form.name.trim(), current_name: form.nameBase } : {}),
    }
    setConflict(null)
    const session = sameSession()
    let updated: Workspace | undefined
    const ok = await run(async () => {
      try {
        updated = await api<Workspace>(`/api/workspaces/${workspace.id}`, { method: 'PATCH', body })
      } catch (e) {
        if (e instanceof ApiError && e.code === 'workspace_name_changed') {
          const current = (e.body as { current: string }).current
          setForm((f) => ({ ...f, nameBase: current }))
          setConflict(current)
          window.dispatchEvent(new Event(WORKSPACE_RENAMED))
        }
        throw e
      }
    })
    if (ok) {
      const saved = updated
      setForm((f) => ({
        ...f,
        ...(body.name !== undefined && saved ? { name: saved.name, nameBase: saved.name } : {}),
        ...(body.locale !== undefined ? { localeBase: body.locale || DEFAULT_LOCALE } : {}),
      }))
      if (saved && body.name !== undefined) {
        window.dispatchEvent(new Event(WORKSPACE_RENAMED))
      }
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
      <Panel plain>
        <form className="settings-form" onSubmit={submit}>
          <Field label={t('settings.general.workspaceName')}>
            <Input
              disabled={busy}
              value={form.name}
              onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))}
              required
              maxLength={200}
              dir="auto"
            />
          </Field>
          {conflict !== null && <p role="alert">{t('settings.general.nameChanged', { name: conflict })}</p>}
          <Field label={t('settings.general.language')} hint={t('settings.general.languageHelp')}>
            <Select value={form.locale} onChange={(e) => setForm((f) => ({ ...f, locale: e.target.value }))}>
              {LOCALES.map((tag) => (
                <option key={tag} value={tag} lang={tag}>
                  {localeName(tag)}
                </option>
              ))}
            </Select>
          </Field>
          <Alert error={conflict === null ? error : null} />
          <FormActions>
            <Button type="submit" variant="primary" loading={busy}>
              {t('settings.general.save')}
            </Button>
          </FormActions>
        </form>
      </Panel>
      <PublicLinksPanel workspace={workspace.id} operator={operator} />
      <TwoFactorRequirementPanel key={`${workspace.id}:${workspace.require_two_factor}`} workspace={workspace} />
      <UploadScanPanel workspace={workspace.id} />
      {computers && <ComputersSwitchPanel workspace={workspace.id} user={user} />}
    </SettingsTab>
  )
}
