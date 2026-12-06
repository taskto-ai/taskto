import { type FormEvent, useEffect, useRef, useState } from 'react'
import { api, ME_CHANGED, type Me } from '../api'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { toast } from '../ui/Toast'
import { Alert, FormActions, Section, SettingsTab, useAction } from './parts'

const MAX_NAME = 100

export function ProfileTab({ name: current }: { name: string }) {
  const t = useT()
  const [name, setName] = useState(current)
  const [saved, setSaved] = useState(current)
  const action = useAction()
  const trimmed = name.trim()
  const unchanged = trimmed === saved
  const tooLong = Array.from(trimmed).length > MAX_NAME

  const known = useRef(current)
  const remember = (next: string) => {
    known.current = next
    setSaved(next)
  }

  useEffect(() => {
    const before = known.current
    setName((draft) => (draft.trim() === before ? current : draft))
    remember(current)
  }, [current])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (trimmed === '' || unchanged || tooLong) return
    const sent = trimmed
    let stored = ''
    const ok = await action.run(async () => {
      const me = await api<Me>('/api/me', { method: 'PATCH', body: { name: sent } })
      stored = me.user.name
    })
    if (!ok) return
    setName((draft) => (draft.trim() === sent ? stored : draft))
    remember(stored)
    window.dispatchEvent(new CustomEvent(ME_CHANGED))
    toast({ message: t('settings.profile.saved'), tone: 'success' })
  }

  return (
    <SettingsTab title={t('settings.tabs.profile')} help={t('settings.help.profile')}>
      <Section title={t('settings.profile.title')} help={t('settings.profile.intro')}>
        <Panel padded>
          <form className="settings-form" onSubmit={submit}>
            <Field
              label={t('settings.profile.name')}
              hint={t('settings.profile.hint', { max: MAX_NAME })}
              error={tooLong ? t('errors.name_length', { max: MAX_NAME }) : undefined}
              required
            >
              <Input value={name} onChange={(e) => setName(e.target.value)} autoComplete="name" />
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
    </SettingsTab>
  )
}
