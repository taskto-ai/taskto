import { type FormEvent, useEffect, useRef, useState } from 'react'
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

export function GeneralTab({ workspace, user, computers }: { workspace: Workspace; user: number; computers: boolean }) {
  const t = useT()
  const [name, setName] = useState(workspace.name)
  const [savedName, setSavedName] = useState(workspace.name)
  const knownName = useRef(workspace.name)
  const [conflict, setConflict] = useState<string | null>(null)
  const [locale, setLocale] = useState(workspace.locale || DEFAULT_LOCALE)
  useEffect(() => {
    const previous = knownName.current
    knownName.current = workspace.name
    setName((draft) => (draft === previous ? workspace.name : draft))
    setSavedName(workspace.name)
  }, [workspace.name])
  useEffect(() => setLocale(workspace.locale || DEFAULT_LOCALE), [workspace.locale])
  const { busy, error, run } = useAction()
  const mounted = useMounted()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const body = {
      locale: locale === DEFAULT_LOCALE ? '' : locale,
      ...(name.trim() !== savedName ? { name: name.trim(), current_name: savedName } : {}),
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
          setSavedName(current)
          setConflict(current)
          window.dispatchEvent(new Event(WORKSPACE_RENAMED))
        }
        throw e
      }
    })
    if (ok) {
      if (updated && body.name !== undefined) {
        setName(updated.name)
        setSavedName(updated.name)
        window.dispatchEvent(new Event(WORKSPACE_RENAMED))
      }
      await setPreferences({ workspace: body.locale })
      if (!session() || !mounted.current) return
      toast({ message: translate('settings.general.saved'), tone: 'success' })
    }
  }
  return (
    <SettingsTab title={t('settings.tabs.general')} help={t('settings.help.general')}>
      <Panel padded>
        <form className="settings-form" onSubmit={submit}>
          <Field label={t('settings.general.workspaceName')}>
            <Input
              disabled={busy}
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
              maxLength={200}
              dir="auto"
            />
          </Field>
          {conflict !== null && <p role="alert">{t('settings.general.nameChanged', { name: conflict })}</p>}
          <Field label={t('settings.general.language')} hint={t('settings.general.languageHelp')}>
            <Select value={locale} onChange={(e) => setLocale(e.target.value)}>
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
      <PublicLinksPanel workspace={workspace.id} />
      {computers && <ComputersSwitchPanel workspace={workspace.id} user={user} />}
    </SettingsTab>
  )
}
