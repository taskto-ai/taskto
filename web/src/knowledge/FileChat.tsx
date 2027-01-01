import { useState } from 'react'
import { api, type Conversation, type ConversationMembers, errorText, forAccount, ws } from '../api'
import { type Citation, citeInConversation } from '../conversations/citation'
import { documentToken, linkToken } from '../conversations/mentionSearch'
import { createConversation } from '../conversations/startConversation'
import { filesFolderPath, isPersonalPath } from '../files/personalPaths'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { routePath, useNavigate } from '../router'
import { sameLogin, sessionUser } from '../session'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Input } from '../ui/Input'
import { MenuItem } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'

type Source = { space: number; path: string; folder: boolean; pick: boolean; personal: boolean; version?: string }
export function useFileChat(workspace: number, space: number | undefined, personal: boolean) {
  const t = useT()
  const [source, setSource] = useState<Source | null>(null)
  const actions = (path: string, { folder = false, version }: { folder?: boolean; version?: string } = {}) => {
    if (!space) return null
    const show = (pick: boolean) => setSource({ space, path, folder, pick, personal, version })
    return (
      <>
        {!folder && (
          <MenuItem icon="at" onSelect={() => show(true)}>
            {t('knowledge.tree.cite')}
          </MenuItem>
        )}
        <MenuItem icon="conversations" onSelect={() => show(false)}>
          {t(folder ? 'knowledge.tree.chatFolder' : 'knowledge.tree.chatFile')}
        </MenuItem>
      </>
    )
  }
  return {
    actions,
    dialog:
      source && source.space === space ? (
        <FileChat workspace={workspace} source={source} close={() => setSource(null)} />
      ) : null,
  }
}

function citationOf(source: Source, workspace: number, folderLabel: string): Citation {
  const { space, path, folder, personal, version } = source
  if (!folder) {
    return !personal || !isPersonalPath(path) || !version
      ? { text: documentToken(workspace, { space_id: space, path, title: '' }) }
      : { file: { path, version } }
  }
  if (!personal) return { text: folderLabel }
  const href = isPersonalPath(path)
    ? filesFolderPath(workspace, path)
    : routePath({ workspace, section: 'knowledge', item: String(space) })
  return { text: linkToken(folderLabel, href) }
}

function FileChat({ workspace, source, close }: { workspace: number; source: Source; close: () => void }) {
  const t = useT()
  const { path, space, folder, pick } = source
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [filter, setFilter] = useState('')
  const mounted = useMounted()
  const go = useNavigate()
  const [mine] = useState(sameLogin)
  const user = sessionUser()
  const list = useLoad(async () => {
    if (!pick) return []
    const data = await api<{ conversations: Conversation[] }>(`${ws(workspace)}/conversations`, {
      headers: user === null ? {} : forAccount(user),
    })
    return mine()
      ? data.conversations.filter((c) => c.workspace_id === workspace && c.role === 'owner' && !c.archived_at)
      : []
  }, [workspace, pick, mine, user])
  const choose = async (existing?: Conversation) => {
    if (busy || !mine()) return
    setBusy(true)
    setError('')
    try {
      const c = existing ?? (await createConversation(workspace, { defaults: 'all' }))
      if (!mounted.current || !mine()) return
      if (c.workspace_id !== workspace || c.role !== 'owner' || c.archived_at) throw new Error()
      if (existing && source.personal) {
        const { members } = await api<ConversationMembers>(`${ws(workspace)}/conversations/${c.id}/members`, {
          headers: user === null ? {} : forAccount(user),
        })
        if (!mounted.current || !mine()) return
        if (members !== null && (!Array.isArray(members) || members.length > 0)) {
          setError(t('knowledge.tree.privateChat'))
          setBusy(false)
          return
        }
      }
      const folderLabel = t('knowledge.tree.folderReference', { space: String(space), path: JSON.stringify(path) })
      close()
      citeInConversation(go, workspace, c.id, citationOf(source, workspace, folderLabel))
    } catch (e) {
      if (mounted.current && mine()) {
        setError(errorText(e))
        setBusy(false)
      }
    }
  }
  const title = (c: Conversation) => c.title || t('conversations.mentionUntitled')
  const matches = list.data?.filter((c) => title(c).toLowerCase().includes(filter.trim().toLowerCase()))
  return (
    <Dialog
      open
      onClose={close}
      dismissible={!busy}
      title={t(pick ? 'knowledge.tree.cite' : folder ? 'knowledge.tree.chatFolder' : 'knowledge.tree.chatFile')}
      actions={
        <>
          <Button disabled={busy} onClick={close}>
            {t('common.cancel')}
          </Button>
          <Button variant="primary" loading={busy} onClick={() => void choose()}>
            {t('knowledge.tree.newChat')}
          </Button>
        </>
      }
    >
      <p>
        <bdi>{path}</bdi>
      </p>
      <p>{t('knowledge.tree.chatHelp')}</p>
      {error && <Notice tone="danger">{error}</Notice>}
      {pick && (
        <>
          <Input
            type="search"
            data-autofocus
            value={filter}
            aria-label={t('knowledge.tree.findChat')}
            placeholder={t('knowledge.tree.findChat')}
            onChange={(e) => setFilter(e.target.value)}
          />
          {list.error && (
            <Notice tone="danger" action={<Button onClick={list.reload}>{t('app.tryAgain')}</Button>}>
              {list.error}
            </Notice>
          )}
          {matches?.length === 0 && <p role="status">{t('knowledge.tree.noChats')}</p>}
          <Rows label={t('shell.sections.conversations')}>
            {matches?.map((c) => (
              <Row key={c.id} title={<bdi>{title(c)}</bdi>} onOpen={() => void choose(c)} />
            ))}
          </Rows>
        </>
      )}
    </Dialog>
  )
}
