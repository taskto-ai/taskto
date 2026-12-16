import { useState } from 'react'
import { api, type Skill, type Space, ws } from '../api'
import { createConversation } from '../conversations/startConversation'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { routePath, useNavigate } from '../router'
import { sameLogin } from '../session'
import { matchesSkill } from '../skillSearch'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { draftKey, writeDraft } from '../uiState'
import { Alert, Loading, useAction } from './parts'

type Source = Skill & { folder: string; digest: string }
export function FolderSkills({ workspace, spaces }: { workspace: number; spaces: Space[] }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  const [id, setId] = useState(0)
  const [prefix, setPrefix] = useState('')
  const [scan, setScan] = useState<{ id: number; prefix: string } | null>(null)
  const action = useAction()
  const close = () => {
    setOpen(false)
    setScan(null)
  }
  return (
    <>
      <Button onClick={() => setOpen(true)}>{t('settings.skills.folder.title')}</Button>
      {open && (
        <Dialog open size="lg" title={t('settings.skills.folder.title')} dismissible={!action.busy} onClose={close}>
          <p>{t('settings.skills.folder.help')}</p>
          <Field label={t('settings.skills.folder.space')}>
            <Select
              value={id}
              disabled={action.busy}
              onChange={(e) => {
                setId(Number(e.target.value))
                setScan(null)
                setPrefix('')
              }}
            >
              <option value={0}>{t('settings.skills.folder.choose')}</option>
              {spaces.map((space) => (
                <option key={space.id} value={space.id}>
                  {space.name}
                </option>
              ))}
            </Select>
          </Field>
          <Field label={t('settings.skills.folder.prefix')}>
            <Input
              value={prefix}
              disabled={action.busy}
              onChange={(e) => {
                setPrefix(e.target.value)
                setScan(null)
              }}
            />
          </Field>
          <Button disabled={!id || action.busy} onClick={() => setScan({ id, prefix })}>
            {t('settings.skills.folder.scan')}
          </Button>
          {scan && <Results workspace={workspace} scan={scan} action={action} />}
        </Dialog>
      )}
    </>
  )
}
function Results({
  workspace,
  scan,
  action,
}: {
  workspace: number
  scan: { id: number; prefix: string }
  action: ReturnType<typeof useAction>
}) {
  const t = useT()
  const navigate = useNavigate()
  const [query, setQuery] = useState('')
  const url = `${ws(workspace)}/spaces/${scan.id}/folder-skills`
  const list = useLoad(() => api<Source[]>(`${url}?prefix=${encodeURIComponent(scan.prefix)}`), [url, scan])
  const matches = list.data?.filter((s) => matchesSkill(query, s.origin, s.name, s.description))
  const select = async (s: Source, chat: boolean) => {
    const same = sameLogin()
    const ok = await action.run(async () => {
      const conversation = chat ? (await createConversation(workspace)).id : undefined
      if (!same()) return
      await api(url, {
        method: 'POST',
        body: { path: s.origin, digest: s.digest, conversation, enabled: chat ? undefined : !s.enabled },
      })
      if (conversation && same()) {
        writeDraft(
          draftKey('message', `${ws(workspace)}/conversations/${conversation}`),
          t('conversations.composer.useSkill', { name: s.name }),
        )
        navigate(routePath({ workspace, section: 'conversations', item: String(conversation) }))
      }
    })
    if (!ok || !chat) list.reload()
  }
  return (
    <>
      <Alert error={action.error ?? list.error} />
      {list.loading && <Loading />}
      {list.data && !list.loading && !list.error && (
        <>
          <Field label={t('settings.skills.search')}>
            <Input value={query} type="search" onChange={(e) => setQuery(e.target.value)} />
          </Field>
          {!matches?.length ? (
            <p>{t('settings.skills.noMatches')}</p>
          ) : (
            <Panel>
              <Rows label={t('settings.skills.folder.title')}>
                {matches.map((s) => (
                  <Row key={s.origin} title={s.name} detail={s.origin}>
                    <p>{s.description}</p>
                    <pre className="skills-source" dir="auto">
                      {s.body}
                    </pre>
                    <Button size="sm" disabled={action.busy} onClick={() => select(s, false)}>
                      {t(s.enabled ? 'settings.skills.folder.off' : 'settings.skills.folder.enable')}
                    </Button>
                    {s.enabled && (
                      <Button size="sm" disabled={action.busy} onClick={() => select(s, true)}>
                        {t('settings.skills.folder.chat')}
                      </Button>
                    )}
                  </Row>
                ))}
              </Rows>
            </Panel>
          )}
        </>
      )}
    </>
  )
}
