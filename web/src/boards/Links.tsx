import { type FormEvent, useState } from 'react'
import { api, type Card, type Conversation, ws } from '../api'
import { conversationTitle } from '../conversations/title'
import { useT } from '../i18n'
import { docLabel } from '../knowledge/docs'
import { useLoad } from '../load'
import { documentItem, Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { IconButton } from '../ui/IconButton'
import { Select } from '../ui/Select'
import { DocumentPicker } from './DocumentPicker'

type LinkChange = (fields: (base: Card) => Partial<Pick<Card, 'docs' | 'conversations'>>) => Promise<boolean>

export function Documents({
  workspace,
  space,
  card,
  canWrite,
  busy,
  onOpenPicker,
  onChange,
}: {
  workspace: number
  space: number
  card: Card
  canWrite: boolean
  busy: boolean
  onOpenPicker: () => void
  onChange: LinkChange
}) {
  const t = useT()
  return (
    <div className="ui-board-links">
      {card.docs.length === 0 && <span className="ui-board-muted">{t('boards.noDocuments')}</span>}
      {card.docs.length > 0 && (
        <ul className="ui-board-link-list">
          {card.docs.map((p) => (
            <li key={p} className="ui-board-link">
              <Link
                href={routePath({ workspace, section: 'knowledge', item: documentItem(space, p) })}
                className="ui-board-anchor"
              >
                {docLabel(p)}
              </Link>
              {canWrite && (
                <IconButton
                  icon="close"
                  size="sm"
                  label={t('boards.unlinkNamed', { name: docLabel(p) })}
                  disabled={busy}
                  onClick={() => onChange((base) => ({ docs: base.docs.filter((x) => x !== p) }))}
                />
              )}
            </li>
          ))}
        </ul>
      )}
      {canWrite && (
        <DocumentPicker
          base={`${ws(workspace)}/spaces/${space}`}
          linked={card.docs}
          busy={busy}
          onOpen={onOpenPicker}
          onPick={(path) => onChange((base) => ({ docs: [...base.docs, path] }))}
        />
      )}
    </div>
  )
}

export function Conversations({
  workspace,
  card,
  canWrite,
  busy,
  onChange,
}: {
  workspace: number
  card: Card
  canWrite: boolean
  busy: boolean
  onChange: LinkChange
}) {
  const needed = canWrite || card.conversations.length > 0
  const mine = useLoad(
    () =>
      needed
        ? Promise.all(
            ['', '?archived=true'].map((q) =>
              api<{ conversations: Conversation[] }>(`${ws(workspace)}/conversations${q}`).then((r) => r.conversations),
            ),
          ).then((lists) => lists.flat())
        : Promise.resolve([]),
    [workspace, needed],
  )
  const [chosen, setChosen] = useState('')
  const t = useT()
  const own = (id: string) => mine.data?.find((c) => String(c.id) === id)
  const linkable = (mine.data ?? []).filter((c) => !card.conversations.includes(String(c.id)))

  const linkConversation = async (e: FormEvent) => {
    e.preventDefault()
    if (await onChange((base) => ({ conversations: [...base.conversations, chosen] }))) setChosen('')
  }

  return (
    <div className="ui-board-links">
      {card.conversations.length === 0 && <span className="ui-board-muted">{t('boards.noConversations')}</span>}
      {card.conversations.length > 0 && (
        <ul className="ui-board-link-list">
          {card.conversations.map((id) => {
            const c = own(id)
            const title = c ? conversationTitle(c) : t('boards.conversation')
            return (
              <li key={id} className="ui-board-link">
                {c ? (
                  <Link href={routePath({ workspace, section: 'conversations', item: id })} className="ui-board-anchor">
                    {title}
                  </Link>
                ) : (
                  <span className="ui-board-muted">
                    {mine.data ? t('boards.othersConversation') : t('boards.conversationLoading')}
                  </span>
                )}
                {canWrite && (
                  <IconButton
                    icon="close"
                    size="sm"
                    label={c ? t('boards.unlinkNamed', { name: title }) : t('boards.unlinkConversation')}
                    disabled={busy}
                    onClick={() => onChange((base) => ({ conversations: base.conversations.filter((x) => x !== id) }))}
                  />
                )}
              </li>
            )
          })}
        </ul>
      )}
      {canWrite && linkable.length > 0 && (
        <form className="ui-board-inline" aria-label={t('boards.linkConversation')} onSubmit={linkConversation}>
          <Select
            size="sm"
            className="ui-board-grow"
            aria-label={t('boards.conversation')}
            value={chosen}
            onChange={(e) => setChosen(e.target.value)}
          >
            <option value="">{t('boards.chooseConversation')}</option>
            {linkable.map((c) => (
              <option key={c.id} value={String(c.id)}>
                {conversationTitle(c)}
              </option>
            ))}
          </Select>
          <Button type="submit" size="sm" disabled={busy || !chosen}>
            {t('boards.link')}
          </Button>
        </form>
      )}
    </div>
  )
}
