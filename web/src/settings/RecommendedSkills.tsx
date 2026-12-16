import { useState } from 'react'
import { api, type Skill } from '../api'
import type { SkillRecommendations } from '../api.gen'
import { useLocale, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Switch } from '../ui/Switch'
import { Alert, Loading, MoreAbout, useAction } from './parts'
import { SkillMentions } from './SkillMentions'

export function followsRelease(skill: Skill) {
  return skill.scope === 'user' && skill.origin.startsWith('recommended:')
}

type Props = {
  base: string
  installed: Skill[]
  disabled: boolean
  reload: () => void
  error: string | null
}

export function RecommendedSkills(props: Props) {
  const t = useT()
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button size="sm" disabled={props.disabled} onClick={() => setOpen(true)}>
        {t('settings.skills.pack.title')}
      </Button>
      {open && <Pack {...props} close={() => setOpen(false)} />}
    </>
  )
}

function Pack({ base, installed, disabled, reload, error, close }: Props & { close: () => void }) {
  const t = useT()
  const locale = useLocale().startsWith('pt') ? 'pt-BR' : 'en'
  const url = `${base}/recommended`
  const pack = useLoad(() => api<SkillRecommendations>(`${url}?locale=${locale}`), [url, locale])
  const action = useAction()
  const toggle = async (name: string, current: Skill | undefined, enabled: boolean) => {
    await action.run(() =>
      current
        ? api(`${base}/${current.id}`, { method: 'PATCH', body: { enabled } })
        : api(url, { method: 'POST', body: { name, locale } }),
    )
    reload()
  }
  return (
    <Dialog
      open
      title={t('settings.skills.pack.title')}
      dismissible={!action.busy}
      onClose={close}
      actions={
        <Button onClick={close} disabled={action.busy}>
          {t('settings.skills.close')}
        </Button>
      }
    >
      <p>{t('settings.skills.pack.help')}</p>
      <Alert error={action.error ?? pack.error ?? error} />
      {pack.loading && <Loading />}
      {pack.data && (
        <Panel>
          <Rows label={t('settings.skills.pack.title')}>
            {pack.data.skills.map((item) => {
              const current = installed.find((skill) => skill.name === item.name)
              const taken = current && !followsRelease(current)
              const shown = current && !taken ? current : item
              return (
                <Row
                  key={item.name}
                  title={shown.title}
                  detail={
                    <>
                      {shown.description} <SkillMentions skill={shown} />
                    </>
                  }
                  actions={
                    taken ? (
                      <span>{t('settings.skills.pack.taken')}</span>
                    ) : (
                      <Switch
                        label={t('settings.skills.on')}
                        aria-label={t('common.labelFor', { label: t('settings.skills.on'), name: shown.title })}
                        checked={current?.enabled ?? false}
                        disabled={disabled || action.busy}
                        onChange={(e) => toggle(item.name, current, e.target.checked)}
                      />
                    )
                  }
                >
                  <MoreAbout label={t('settings.skills.fields.body')}>
                    <p>{shown.body}</p>
                  </MoreAbout>
                </Row>
              )
            })}
          </Rows>
        </Panel>
      )}
    </Dialog>
  )
}
