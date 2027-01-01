import { type FormEvent, useId, useState } from 'react'
import { agentIcon, agentScope, availableSkills } from '../agentProfiles'
import { api, type SkillList, type SkillScope, ws } from '../api'
import type { AgentProfile } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Markdown } from '../markdown'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Icon } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Select } from '../ui/Select'
import { Textarea } from '../ui/Textarea'
import { toast } from '../ui/Toast'
import { Alert, FormError, Loading, useAction } from './parts'
import './Skills.css'

const starters = [
  ['sales', 'sales-assistant', 'file'],
  ['support', 'customer-support', 'conversations'],
  ['hr', 'hr-assistant', 'shield'],
  ['project', 'project-manager', 'boards'],
  ['personalPlan', 'personal-assistant', 'clock'],
] as const

type Copy = Pick<AgentProfile, 'title' | 'name' | 'icon' | 'description' | 'instructions'>
type Props = {
  workspace: number
  base: string
  scope: SkillScope
  spaceId?: number
  audience: string
  profile?: AgentProfile
  manage: boolean
  close: () => void
  saved: () => void
}

export function AgentDialog(props: Props) {
  const { audience, profile, close, manage } = props
  const t = useT()
  const [copy, setCopy] = useState<Copy | undefined>(profile)
  if (!manage && profile)
    return (
      <Dialog open title={profile.title} description={audience} onClose={close} size="lg">
        <div className="settings-form">
          <p>{profile.description}</p>
          <Panel plain>
            <Markdown text={profile.instructions} />
          </Panel>
          <p>{t(profile.skills_mode === 'all' ? 'settings.agents.all' : 'settings.agents.selected')}</p>
          {profile.skills_mode === 'selected' && <Skills {...props} ids={profile.skill_ids} />}
        </div>
      </Dialog>
    )
  if (copy) return <Editor {...props} initial={copy} />
  return (
    <Dialog
      open
      title={t('settings.agents.add')}
      description={audience}
      onClose={close}
      actions={<Button onClick={close}>{t('common.cancel')}</Button>}
    >
      <div className="settings-form">
        <p>{t('settings.agents.pick')}</p>
        <Button
          icon="plus"
          onClick={() => setCopy({ name: '', title: '', icon: 'conversations', description: '', instructions: '' })}
        >
          {t('settings.agents.blank')}
        </Button>
        <Panel>
          <Rows>
            {starters.map(([key, name, icon]) => {
              const title = t(`settings.agents.${key}.title`)
              const detail = t(`settings.agents.${key}.description`)
              return (
                <Row
                  key={name}
                  leading={<Icon name={agentIcon(icon)} />}
                  title={title}
                  detail={detail}
                  onOpen={() =>
                    setCopy({
                      title,
                      name,
                      icon,
                      description: detail,
                      instructions: t(`settings.agents.${key}.instructions`),
                    })
                  }
                />
              )
            })}
          </Rows>
        </Panel>
      </div>
    </Dialog>
  )
}

function invalidInstructions(value: string) {
  return (
    new TextEncoder().encode(value).length > 16384 ||
    Array.from(value).some((c) => c !== '\n' && c !== '\r' && c !== '\t' && /[\p{Cc}\p{Cs}]/u.test(c))
  )
}

function Editor(props: Props & { initial: Copy }) {
  const { base, audience, initial, profile, close, saved } = props
  const t = useT()
  const form = useId()
  const action = useAction()
  const [name, setName] = useState(initial.name)
  const [title, setTitle] = useState(initial.title)
  const [icon, setIcon] = useState(initial.icon)
  const [description, setDescription] = useState(initial.description)
  const [instructions, setInstructions] = useState(initial.instructions)
  const [preview, setPreview] = useState(false)
  const [mode, setMode] = useState(profile?.skills_mode ?? 'all')
  const [ids, setIds] = useState<number[]>(profile?.skill_ids ?? [])
  const tooLong = (text: string, max: number) =>
    Array.from(text).length > max ? t('settings.agents.length', { max }) : null
  const titleError = tooLong(title, 100)
  const descriptionError = tooLong(description, 300)
  const invalid = invalidInstructions(instructions)
  const blocked = invalid || Boolean(titleError || descriptionError)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (action.busy || blocked) return
    const body = {
      name,
      title,
      icon,
      description,
      instructions,
      skills_mode: mode,
      skill_ids: mode === 'all' ? [] : ids,
    }
    const patch: Partial<typeof body> = {}
    if (profile) {
      if (name !== profile.name) patch.name = name
      if (title !== profile.title) patch.title = title
      if (icon !== profile.icon) patch.icon = icon
      if (description !== profile.description) patch.description = description
      if (instructions !== profile.instructions) patch.instructions = instructions
      if (mode !== profile.skills_mode || ids !== profile.skill_ids) {
        patch.skills_mode = mode
        patch.skill_ids = body.skill_ids
      }
      if (!Object.keys(patch).length) return close()
    }
    const ok = await action.run(() =>
      profile ? api(`${base}/${profile.id}`, { method: 'PATCH', body: patch }) : api(base, { method: 'POST', body }),
    )
    if (ok) {
      toast({ message: t('settings.general.saved'), tone: 'success' })
      saved()
    }
  }
  return (
    <Dialog
      open
      size="lg"
      title={t(profile ? 'settings.agents.edit' : 'settings.agents.add')}
      description={audience}
      onClose={close}
      dismissible={!action.busy}
      actions={
        <>
          <Button disabled={action.busy} onClick={close}>
            {t('common.cancel')}
          </Button>
          <Button form={form} type="submit" variant="primary" loading={action.busy} disabled={blocked}>
            {t('settings.agents.save')}
          </Button>
        </>
      }
    >
      <form id={form} className="settings-form" onSubmit={submit}>
        <Field label={t('settings.skills.fields.title')} error={titleError} required>
          <Input value={title} onChange={(e) => setTitle(e.target.value)} autoComplete="off" data-autofocus />
        </Field>
        <Field label={t('settings.agents.name')} hint={t('settings.skills.fields.nameHelp')} required>
          <Input
            value={name}
            onChange={(e) => setName(e.target.value)}
            autoCapitalize="none"
            spellCheck={false}
            pattern="[a-z][a-z0-9\-]{1,39}"
            autoComplete="off"
          />
        </Field>
        <div className="skills-group">
          <span>{t('settings.agents.icon')}</span>
          <div>
            <SegmentedControl
              size="sm"
              label={t('settings.agents.icon')}
              value={icon}
              onChange={setIcon}
              options={starters.map(([, , value]) => ({
                value,
                icon: agentIcon(value),
                label: null,
                accessibleName: t(`settings.agents.icons.${value}`),
              }))}
            />
          </div>
        </div>
        <Field label={t('settings.agents.description')} error={descriptionError} required>
          <Input value={description} onChange={(e) => setDescription(e.target.value)} />
        </Field>
        <Field
          label={t('settings.skills.fields.body')}
          hint={t('settings.agents.instructionsHint')}
          error={invalid ? t('settings.agents.invalid') : null}
        >
          <Textarea
            className="skills-body"
            value={instructions}
            onChange={(e) => setInstructions(e.target.value)}
            rows={9}
          />
        </Field>
        <div>
          <Button size="sm" aria-pressed={preview} onClick={() => setPreview(!preview)}>
            {t('settings.skills.preview')}
          </Button>
        </div>
        {preview && (
          <Panel plain>
            {instructions.trim() ? <Markdown text={instructions} /> : t('settings.skills.previewEmpty')}
          </Panel>
        )}
        <Field label={t('settings.skills.title')}>
          <Select value={mode} onChange={(e) => setMode(e.target.value === 'all' ? 'all' : 'selected')}>
            <option value="all">{t('settings.agents.all')}</option>
            <option value="selected">{t('settings.agents.selected')}</option>
          </Select>
        </Field>
        {mode === 'selected' && <Skills {...props} ids={ids} change={setIds} />}
        <p className="settings-muted">{t('settings.agents.help')}</p>
        <FormError error={action.error} />
      </form>
    </Dialog>
  )
}

async function profileSkills(workspace: number, scope: Props['scope'], spaceId?: number) {
  if (scope === 'user') return availableSkills(workspace)
  const paths = [`${ws(workspace)}/skills`]
  if (scope === 'space' && spaceId) paths.unshift(`${ws(workspace)}/spaces/${spaceId}/skills`)
  const lists = await Promise.all(paths.map((path) => api<SkillList>(path)))
  return lists.flatMap(({ skills }) => skills.filter((skill) => skill.enabled))
}

function Skills({
  workspace,
  scope,
  spaceId,
  ids,
  change,
}: Pick<Props, 'workspace' | 'scope' | 'spaceId'> & { ids: number[]; change?: (ids: number[]) => void }) {
  const t = useT()
  const list = useLoad(() => profileSkills(workspace, scope, spaceId), [workspace, scope, spaceId])
  if (list.error)
    return (
      <>
        <Alert error={list.error} />
        <Button onClick={list.reload}>{t('app.tryAgain')}</Button>
      </>
    )
  if (!list.data) return <Loading />
  const choices = list.data
  const saved = ids.filter((id) => choices.some((skill) => skill.id === id))
  return (
    <div className="skills-group">
      {choices.map((skill) => {
        const checked = ids.includes(skill.id)
        const label = `${skill.title} (/${skill.name}) — ${skill.space_id ? t('conversations.composer.skillSpace', { id: skill.space_id }) : agentScope(t, skill.scope)}`
        return change ? (
          <Checkbox
            key={skill.id}
            label={label}
            checked={checked}
            onChange={() => change(checked ? ids.filter((id) => id !== skill.id) : [...ids, skill.id])}
          />
        ) : checked ? (
          <p key={skill.id}>{label}</p>
        ) : null
      })}
      {!saved.length && <p className="settings-muted">{t('settings.agents.noSkills')}</p>}
      {saved.length !== ids.length && (
        <>
          <p>{t('settings.agents.missing')}</p>
          {change && <Button onClick={() => change(saved)}>{t('settings.agents.clear')}</Button>}
        </>
      )}
    </div>
  )
}
