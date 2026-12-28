import { type FormEvent, useId, useLayoutEffect, useRef, useState } from 'react'
import { api, type Skill, type SkillList, type Space, ws } from '../api'
import type { GallerySkill, SkillGalleryList } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Markdown } from '../markdown'
import { matchesSkill } from '../skillSearch'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Heading } from '../ui/Heading'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { Switch } from '../ui/Switch'
import { Tabs, tabPanelProps } from '../ui/Tabs'
import { Textarea } from '../ui/Textarea'
import { toast } from '../ui/Toast'
import type { Scope } from './areas'
import { FolderSkills } from './FolderSkills'
import { AboutTip, Alert, FormActions, Loading, MoreAbout, Section, SettingsTab, useAction } from './parts'
import { SkillReviews, SubmitSkill } from './queuedSkills'
import { followsRelease, RecommendedSkills } from './RecommendedSkills'
import { SkillMentions } from './SkillMentions'
import './Skills.css'

type SkillsProps = { workspace: number; scope: Scope; operator?: boolean }
export function SkillsTab({ workspace, scope, operator }: SkillsProps) {
  const t = useT()
  const id = useId()
  const [tab, setTab] = useState('installed')
  const tabs = [
    { id: 'installed', label: t('settings.skills.review.installed') },
    { id: 'discover', label: t('settings.skills.review.discover') },
    { id: 'mine', label: t('settings.skills.review.mine') },
  ]
  if (operator) tabs.push({ id: 'review', label: t('settings.skills.review.queue') })
  return (
    <SettingsTab
      title={t('settings.skills.title')}
      titleAction={
        <AboutTip size="md" name={t('settings.skills.title')}>
          <p>{t('settings.skills.intro')}</p>
        </AboutTip>
      }
      help={t('settings.help.skills')}
    >
      {scope !== 'workspace' && (
        <Tabs label={t('settings.skills.title')} id={id} items={tabs} value={tab} onChange={setTab} />
      )}
      <div className="settings-form" {...(scope === 'workspace' ? {} : tabPanelProps(id, tab))}>
        {scope === 'workspace' || tab === 'installed' || tab === 'discover' ? (
          <Library
            workspace={workspace}
            scope={scope}
            discover={scope !== 'workspace' && tab === 'discover'}
            installed={() => setTab('installed')}
          />
        ) : (
          <SkillReviews key={workspace + tab} workspace={workspace} queue={tab === 'review'} />
        )}
      </div>
    </SettingsTab>
  )
}

function Library({
  workspace,
  scope,
  discover,
  installed,
}: SkillsProps & { discover: boolean; installed: () => void }) {
  const admin = scope === 'workspace'
  const t = useT()
  const spaces = useLoad(
    () => (admin ? Promise.resolve([]) : api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) => r.spaces)),
    [workspace, admin],
  )
  const shared = spaces.data?.filter((s) => s.kind === 'shared')
  const [query, setQuery] = useState('')
  const [gallery, setGallery] = useState(false)
  const [revision, setRevision] = useState(0)
  if (discover)
    return (
      <SkillGallery
        workspace={workspace}
        admin={false}
        spaces={spaces.data ?? []}
        onInstalled={() => {
          setRevision((n) => n + 1)
          installed()
        }}
      />
    )
  return (
    <>
      <FormActions>
        <Button onClick={() => setGallery(true)}>{t('settings.skills.gallery.browse')}</Button>
        {!admin && <FolderSkills key={workspace} workspace={workspace} spaces={spaces.data ?? []} />}
      </FormActions>
      <Field label={t('settings.skills.search')}>
        <Input type="search" value={query} onChange={(e) => setQuery(e.target.value)} />
      </Field>
      {gallery && (
        <SkillGallery
          workspace={workspace}
          admin={admin}
          spaces={spaces.data ?? []}
          onClose={() => setGallery(false)}
          onInstalled={() => {
            setRevision((n) => n + 1)
            setGallery(false)
          }}
        />
      )}
      {!admin && (
        <>
          <Section title={t('settings.skills.mine.title')} help={t('settings.skills.mine.help')}>
            <Skills
              query={query}
              key={`mine-${revision}`}
              base={`/api/me/workspaces/${workspace}/skills`}
              personal
              manage
              name={t('settings.skills.mine.title')}
              showName={false}
            />
          </Section>
          <Section title={t('settings.skills.spaces.title')} help={t('settings.skills.spaces.help')}>
            <Alert error={spaces.error} />
            {!spaces.data && !spaces.error && <Loading />}
            {shared?.length === 0 && <p className="settings-muted">{t('settings.skills.spaces.none')}</p>}
            {shared?.map((s) => (
              <Skills
                query={query}
                key={`${s.id}-${revision}`}
                base={`${ws(workspace)}/spaces/${s.id}/skills`}
                manage={s.access === 'write'}
                name={s.name}
                showName
                onRefused={spaces.reload}
              />
            ))}
          </Section>
        </>
      )}
      <Section title={t('settings.skills.workspace.title')} help={t('settings.skills.workspace.help')}>
        <Skills
          query={query}
          key={`workspace-${revision}`}
          base={`${ws(workspace)}/skills`}
          manage={admin}
          name={t('settings.skills.workspace.title')}
          showName={false}
        />
      </Section>
    </>
  )
}

function SkillGallery({
  workspace,
  admin,
  spaces,
  onClose,
  onInstalled,
}: {
  workspace: number
  admin: boolean
  spaces: Space[]
  onClose?: () => void
  onInstalled: () => void
}) {
  const t = useT()
  const [target, setTarget] = useState(admin ? 'workspace' : 'user')
  const action = useAction()
  const format = useFormat()
  const [folder, setFolder] = useState('')
  const [scope, space] = target.split(':')
  const list = useLoad(() => {
    const query = scope === 'folder' ? '' : `?scope=${scope}${space ? `&space_id=${space}` : ''}`
    return api<SkillGalleryList>(`${ws(workspace)}/skill-gallery${query}`).then((r) => r.skills)
  }, [workspace, scope, space])
  const [query, setQuery] = useState('')
  const [category, setCategory] = useState('')
  const categories = [...new Set(list.data?.flatMap((skill) => skill.categories))].sort()
  const matches = list.data?.filter(
    (skill) =>
      (!category || skill.categories.includes(category)) &&
      matchesSkill(query, skill.id, skill.title, skill.description, ...skill.categories),
  )
  const source =
    scope === 'user'
      ? `/api/me/workspaces/${workspace}/skills`
      : scope === 'workspace'
        ? `${ws(workspace)}/skills`
        : scope === 'space'
          ? `${ws(workspace)}/spaces/${space}/skills`
          : ''
  const installed = useLoad(
    async () => ({ source, items: source ? (await api<SkillList>(source)).skills : [] }),
    [source],
  )
  const upgrades = (item: GallerySkill) =>
    installed.data?.source === source && !list.loading
      ? item.updates.flatMap((id) => installed.data?.items.filter((s) => s.id === id) ?? [])
      : []
  const install = async ({ id, revision }: GallerySkill, replace?: number) => {
    const body = {
      scope,
      space_id: space ? Number(space) : undefined,
      folder: scope === 'folder' ? folder : undefined,
      revision,
      replace,
    }
    if (
      await action.run(() =>
        api(`${ws(workspace)}/skill-gallery/${encodeURIComponent(id)}/install`, { method: 'POST', body }),
      )
    )
      onInstalled()
  }
  const content = (
    <>
      <p className="settings-muted">{t('settings.skills.gallery.advice')}</p>
      <Field label={t('settings.skills.gallery.search')}>
        <Input type="search" value={query} onChange={(e) => setQuery(e.target.value)} data-autofocus />
      </Field>
      {categories.length > 0 && (
        <Field label={t('settings.skills.gallery.category')}>
          <Select value={category} onChange={(e) => setCategory(e.target.value)}>
            <option value="">{t('settings.skills.gallery.all')}</option>
            {categories.map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </Select>
        </Field>
      )}
      {!admin && (
        <Field label={t('settings.skills.gallery.installTo')}>
          <Select value={target} onChange={(e) => setTarget(e.target.value)}>
            <option value="user">{t('settings.skills.gallery.me')}</option>
            {spaces
              .filter((s) => s.access === 'write' && s.kind === 'shared')
              .map((s) => (
                <option key={s.id} value={`space:${s.id}`}>
                  {s.name}
                </option>
              ))}
            {spaces
              .filter((s) => s.access === 'write')
              .map((s) => (
                <option value={`folder:${s.id}`} key={`folder:${s.id}`}>
                  {t('settings.skills.gallery.folder', { name: s.name })}
                </option>
              ))}
          </Select>
        </Field>
      )}
      {scope === 'folder' && (
        <Field label={t('settings.skills.folder.prefix')} hint={t('settings.skills.gallery.folderHelp')}>
          <Input value={folder} onChange={(e) => setFolder(e.target.value)} />
        </Field>
      )}
      <Alert error={list.error ?? action.error ?? installed.error} />
      {!list.data && !list.error && <Loading />}
      {list.data?.length === 0 && <p>{t('settings.skills.gallery.empty')}</p>}
      {list.data && list.data.length > 0 && matches?.length === 0 && (
        <p role="status">{t('settings.skills.noMatches')}</p>
      )}
      {matches && matches.length > 0 && (
        <Panel>
          <Rows label={t('settings.skills.gallery.title')}>
            {matches.map((skill) => (
              <Row
                key={skill.id}
                title={skill.title}
                detail={
                  <Details
                    items={[
                      `${skill.id}@${format.number(skill.version)}`,
                      skill.description,
                      ...skill.categories,
                      <SkillMentions key="mentions" skill={skill} />,
                    ]}
                  />
                }
                actions={
                  <>
                    {upgrades(skill).map((current) => (
                      <Button
                        key={current.id}
                        size="sm"
                        disabled={action.busy || installed.loading}
                        onClick={() => install(skill, current.id)}
                      >
                        {t('settings.skills.gallery.update', { name: current.name })}
                      </Button>
                    ))}
                    <Button size="sm" disabled={action.busy} onClick={() => install(skill)}>
                      {t('settings.skills.gallery.install')}
                    </Button>
                  </>
                }
              >
                <MoreAbout label={t('settings.skills.fields.body')}>
                  <pre className="skills-source">{skill.body}</pre>
                </MoreAbout>
              </Row>
            ))}
          </Rows>
        </Panel>
      )}
    </>
  )
  return onClose ? (
    <Dialog open dismissible={!action.busy} title={t('settings.skills.gallery.title')} onClose={onClose}>
      {content}
    </Dialog>
  ) : (
    content
  )
}

function Skills({
  query,
  base,
  manage,
  name,
  showName,
  onRefused,
  personal = false,
}: {
  query: string
  base: string
  manage: boolean
  name: string
  showName: boolean
  onRefused?: () => void
  personal?: boolean
}) {
  const t = useT()
  const skills = useLoad(() => api<SkillList>(base).then((r) => r.skills), [base])
  const [open, setOpen] = useState<Skill | 'new' | null>(null)
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()

  const refused = () => {
    skills.reload()
    onRefused?.()
  }
  const write = async (change: () => Promise<unknown>) => {
    if (await action.run(change)) skills.reload()
    else refused()
  }
  const toggle = (skill: Skill, enabled: boolean) =>
    write(() => api(`${base}/${skill.id}`, { method: 'PATCH', body: { enabled } }))
  const remove = async (skill: Skill) => {
    const yes = await confirm({
      title: t('settings.skills.removeQuestion', { name: skill.title }),
      body: t('settings.skills.removeBody'),
      confirmLabel: t('settings.skills.removeConfirm'),
      tone: 'danger',
    })
    if (!yes) return
    await write(() => api(`${base}/${skill.id}`, { method: 'DELETE' }))
  }

  const settling = action.busy || !!skills.loading || !!skills.error
  const newButton = manage && (
    <Button size="sm" icon="plus" disabled={settling} onClick={() => setOpen('new')}>
      {showName ? t('settings.skills.newIn', { name }) : t('settings.skills.new')}
    </Button>
  )
  const list = (skills.data ?? []).filter((skill) =>
    matchesSkill(query, name, skill.name, skill.title, skill.description, skill.origin),
  )

  return (
    <div className="skills-group">
      {(showName || newButton) && (
        <div className="skills-head">
          {showName ? (
            <Heading level={3} size="subsection">
              {name}
            </Heading>
          ) : personal ? null : (
            <span />
          )}
          {personal && (
            <RecommendedSkills
              key={base}
              base={base}
              installed={skills.data ?? []}
              disabled={settling}
              reload={skills.reload}
              error={skills.error}
            />
          )}
          {newButton}
        </div>
      )}
      <Alert error={skills.error ?? action.error} />
      {skills.error && (
        <div>
          <Button size="sm" onClick={skills.reload}>
            {t('app.tryAgain')}
          </Button>
        </div>
      )}
      {!skills.data && !skills.error && <Loading lines={2} />}
      {skills.data && list.length === 0 && (
        <p className="settings-muted">
          {t(
            skills.data.length
              ? 'settings.skills.noMatches'
              : manage
                ? 'settings.skills.noneManage'
                : 'settings.skills.none',
          )}
        </p>
      )}
      {list.length > 0 && (
        <Panel>
          <Rows label={t('settings.skills.list', { name })}>
            {list.map((skill) => (
              <Row
                key={skill.id}
                title={skill.title}
                detail={
                  <Details
                    items={[
                      skill.name,
                      skill.description,
                      <SkillMentions key="mentions" skill={skill} />,
                      followsRelease(skill) && t('settings.skills.pack.origin'),
                      skill.origin.startsWith('gallery:') &&
                        t('settings.skills.gallery.origin', { origin: skill.origin.slice(8) }),
                    ]}
                  />
                }
                status={!skill.enabled && <Badge tone="neutral">{t('settings.skills.off')}</Badge>}
                actions={
                  manage ? (
                    <>
                      {personal && !skill.origin && <SubmitSkill base={`${base}/${skill.id}`} name={skill.title} />}
                      <Switch
                        label={t('settings.skills.on')}
                        aria-label={t('common.labelFor', { label: t('settings.skills.on'), name: skill.title })}
                        checked={skill.enabled}
                        disabled={settling}
                        onChange={(e) => toggle(skill, e.target.checked)}
                      />
                      <Button
                        size="sm"
                        aria-label={t('common.labelFor', { label: t('settings.skills.edit'), name: skill.title })}
                        disabled={settling}
                        onClick={() => setOpen(skill)}
                      >
                        {t('settings.skills.edit')}
                      </Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label={t('common.labelFor', { label: t('settings.skills.remove'), name: skill.title })}
                        disabled={settling}
                        onClick={() => remove(skill)}
                      >
                        {t('settings.skills.remove')}
                      </Button>
                    </>
                  ) : (
                    <Button
                      size="sm"
                      aria-label={t('common.labelFor', { label: t('settings.skills.view'), name: skill.title })}
                      onClick={() => setOpen(skill)}
                    >
                      {t('settings.skills.view')}
                    </Button>
                  )
                }
              />
            ))}
          </Rows>
        </Panel>
      )}
      {open && (
        <SkillDialog
          base={base}
          skill={open === 'new' ? null : open}
          readOnly={!manage}
          onClose={() => setOpen(null)}
          onSaved={() => {
            setOpen(null)
            skills.reload()
          }}
          onRefused={refused}
        />
      )}
      {confirmDialog}
    </div>
  )
}

type SkillField = 'title' | 'name' | 'description' | 'body'

const FIELD_OF_CODE: Record<string, SkillField> = {
  skill_title_length: 'title',
  skill_name_invalid: 'name',
  skill_name_taken: 'name',
  skill_description_length: 'description',
  skill_body_length: 'body',
}

function SkillDialog({
  base,
  skill,
  readOnly: openedReadOnly,
  onClose,
  onSaved,
  onRefused,
}: {
  base: string
  skill: Skill | null
  readOnly: boolean
  onClose: () => void
  onSaved: () => void
  onRefused: () => void
}) {
  const t = useT()
  const formId = useId()
  const action = useAction()
  const [readOnly] = useState(openedReadOnly)
  const [title, setTitle] = useState(skill?.title ?? '')
  const [name, setName] = useState(skill?.name ?? '')
  const [description, setDescription] = useState(skill?.description ?? '')
  const [body, setBody] = useState(skill?.body ?? '')
  const [preview, setPreview] = useState(false)
  const field = action.code ? FIELD_OF_CODE[action.code] : undefined
  const fieldError = field ? action.error : null
  const titleInput = useRef<HTMLInputElement>(null)
  const nameInput = useRef<HTMLInputElement>(null)
  const descriptionInput = useRef<HTMLTextAreaElement>(null)
  const bodyInput = useRef<HTMLTextAreaElement>(null)
  useLayoutEffect(() => {
    if (!field || !action.error) return
    const target = { title: titleInput, name: nameInput, description: descriptionInput, body: bodyInput }[field]
    target.current?.focus()
  }, [field, action.error])

  const close = () => {
    if (!action.busy) onClose()
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (action.busy) return
    const patch = skill ? changes(skill, { title, name, description, body }) : null
    if (skill && patch && Object.keys(patch).length === 0) {
      onClose()
      return
    }
    const ok = await action.run(() =>
      skill
        ? api(`${base}/${skill.id}`, { method: 'PATCH', body: patch })
        : api(base, { method: 'POST', body: { title, name, description, body } }),
    )
    if (ok) {
      toast({ message: t('settings.general.saved'), tone: 'success' })
      onSaved()
    } else onRefused()
  }

  if (readOnly && skill) {
    return (
      <Dialog
        open
        onClose={onClose}
        title={skill.title}
        size="lg"
        actions={<Button onClick={onClose}>{t('settings.skills.close')}</Button>}
      >
        <div className="settings-form">
          <p className="settings-muted">{skill.description}</p>
          <Panel plain>
            <Markdown text={skill.body} />
          </Panel>
        </div>
      </Dialog>
    )
  }

  return (
    <Dialog
      open
      onClose={close}
      title={t(skill ? 'settings.skills.editTitle' : 'settings.skills.newTitle')}
      size="lg"
      actions={
        <>
          <Button onClick={close} disabled={action.busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={action.busy}>
            {t(skill ? 'settings.skills.save' : 'settings.skills.create')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        {skill && followsRelease(skill) && <p className="settings-muted">{t('settings.skills.pack.customize')}</p>}
        <Field label={t('settings.skills.fields.title')} required error={field === 'title' ? fieldError : null}>
          <Input
            ref={titleInput}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            maxLength={100}
            placeholder={t('settings.skills.fields.titlePlaceholder')}
            autoComplete="off"
            data-autofocus
          />
        </Field>
        <Field
          label={t('settings.skills.fields.name')}
          hint={t('settings.skills.fields.nameHelp')}
          required
          error={field === 'name' ? fieldError : null}
        >
          <Input
            ref={nameInput}
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={40}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
          />
        </Field>
        <Field
          label={t('settings.skills.fields.description')}
          hint={t('settings.skills.fields.descriptionHelp')}
          required
          error={field === 'description' ? fieldError : null}
        >
          <Textarea
            ref={descriptionInput}
            value={description}
            onChange={(e) => setDescription(e.target.value.replace(/\s*\n\s*/g, ' '))}
            rows={2}
            maxLength={300}
          />
        </Field>
        <Field
          label={t('settings.skills.fields.body')}
          hint={t('settings.skills.fields.bodyHelp')}
          required
          error={field === 'body' ? fieldError : null}
        >
          <Textarea
            ref={bodyInput}
            className="skills-body"
            value={body}
            onChange={(e) => setBody(e.target.value)}
            rows={12}
          />
        </Field>
        <div>
          <Button size="sm" aria-pressed={preview} onClick={() => setPreview(!preview)}>
            {t('settings.skills.preview')}
          </Button>
        </div>
        {preview && (
          <Panel plain aria-label={t('settings.skills.preview')}>
            {body.trim() ? (
              <Markdown text={body} />
            ) : (
              <p className="settings-muted">{t('settings.skills.previewEmpty')}</p>
            )}
          </Panel>
        )}
        <Alert error={field ? null : action.error} />
      </form>
    </Dialog>
  )
}

function changes(skill: Skill, next: Pick<Skill, 'title' | 'name' | 'description' | 'body'>) {
  const out: Partial<Pick<Skill, 'title' | 'name' | 'description' | 'body'>> = {}
  if (next.title !== skill.title) out.title = next.title
  if (next.name !== skill.name) out.name = next.name
  if (next.description !== skill.description) out.description = next.description
  if (next.body !== skill.body) out.body = next.body
  return out
}
