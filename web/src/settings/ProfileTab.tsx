import { type FormEvent, useEffect, useRef, useState } from 'react'
import { api, errorText, ME_CHANGED, type Me, type NameChange, nextNameStamp } from '../api'
import { automaticLocale, LOCALES, localeName, useT } from '../i18n'
import { loginIsCurrent } from '../offline/pendingSignOut'
import { sameSession } from '../session'
import { useLanguagePick } from '../shell/LanguagePicker'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import { ProfilePicture } from './ProfilePicture'
import { Alert, FormActions, Section, SettingsTab, useAction } from './parts'
import { TimeZonePanel } from './TimeZonePanel'

const MAX_NAME = 100
const EDGE_SPACE = /^\p{White_Space}+|\p{White_Space}+$/gu

const trimName = (value: string) => value.replace(EDGE_SPACE, '')

export function ProfileTab({
  user,
  session,
  name: current,
  picture,
  email,
  locale,
  timeZone,
}: {
  user: number
  session?: string
  picture?: string
  name: string
  email: string
  locale: string
  timeZone: string
}) {
  const t = useT()
  const [name, setName] = useState(current)
  const [saved, setSaved] = useState(current)
  const action = useAction()
  const language = useLanguagePick(locale, (error) =>
    toast({ message: t('language.notSaved', { error: errorText(error) }), tone: 'danger' }),
  )
  const trimmed = trimName(name)
  const unchanged = trimmed === saved
  const tooLong = Array.from(trimmed).length > MAX_NAME

  const known = useRef(current)
  const edits = useRef(0)

  useEffect(() => {
    const before = known.current
    known.current = current
    setName((draft) => (draft === before ? current : draft))
    setSaved(current)
  }, [current])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (trimmed === '' || unchanged || tooLong) return
    const sent = trimmed
    const typed = edits.current
    const stamp = nextNameStamp()
    const same = sameSession()
    let stored = ''
    const ok = await action.run(async () => {
      const me = await api<Me>('/api/me', { method: 'PATCH', body: { name: sent } })
      stored = me.user.name
      if (same() && loginIsCurrent(user, session)) {
        const change: NameChange = { user, session: me.session, name: stored, stamp }
        window.dispatchEvent(new CustomEvent(ME_CHANGED, { detail: change }))
      }
    })
    if (!ok || !loginIsCurrent(user, session)) return
    if (edits.current === typed) setName(stored)
    known.current = stored
    setSaved(stored)
    toast({ message: t('settings.profile.saved'), tone: 'success' })
  }

  return (
    <SettingsTab title={t('settings.tabs.profile')} help={t('settings.help.profile')}>
      <ProfilePicture user={user} session={session} name={current} picture={picture} />
      <Section title={t('settings.profile.title')}>
        <Panel plain>
          <form className="settings-form" onSubmit={submit}>
            <Field
              label={t('settings.profile.name')}
              hint={t('settings.profile.hint', { max: MAX_NAME })}
              error={tooLong ? t('errors.name_length', { max: MAX_NAME }) : undefined}
              required
            >
              <Input
                value={name}
                onChange={(e) => {
                  edits.current += 1
                  setName(e.target.value)
                }}
                autoComplete="name"
              />
            </Field>
            <Alert error={action.error} />
            <FormActions>
              <Button
                type="submit"
                variant="primary"
                loading={action.busy}
                disabled={trimmed === '' || unchanged || tooLong}
              >
                {t('settings.profile.save')}
              </Button>
            </FormActions>
          </form>
        </Panel>
      </Section>
      <Section title={t('settings.profile.emailTitle')}>
        <Panel plain>
          <p className="settings-text" dir="auto">
            {email}
          </p>
        </Panel>
      </Section>
      <Section title={t('language.label')}>
        <Panel plain>
          <Field label={t('language.label')}>
            <Select value={language.choice} onChange={(e) => void language.pick(e.target.value)}>
              <option value="">{t('language.automatic', { name: localeName(automaticLocale()) })}</option>
              {(language.choice && !LOCALES.includes(language.choice) ? [...LOCALES, language.choice] : LOCALES).map(
                (tag) => (
                  <option key={tag} value={tag} lang={tag}>
                    {localeName(tag)}
                  </option>
                ),
              )}
            </Select>
          </Field>
        </Panel>
      </Section>
      <TimeZonePanel initial={timeZone} />
    </SettingsTab>
  )
}
