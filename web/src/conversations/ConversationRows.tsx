import { useEffect, useRef, useState } from 'react'
import { api, type ConversationListItem, errorText, ws } from '../api'
import { useFormat, useT } from '../i18n'
import { useMounted } from '../mounted'
import { steps } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { GroupLabel } from '../ui/GroupLabel'
import { MenuItem, MenuSeparator } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { PaneMore } from '../ui/PaneHead'
import { Row, Rows } from '../ui/Rows'
import { Spinner } from '../ui/Spinner'
import { Toolbar } from '../ui/Toolbar'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { listGroups, usePins } from './listGroups'
import { cliDefaultName } from './modelNames'
import { AgentBadge } from './SavedAgent'
import { isUnread, type useSeen } from './seen'
import { conversationListTitle } from './title'

type Props = {
  changed: () => void
  workspace: number
  rows: ConversationListItem[]
  title: string
  mine: boolean
  seen: ReturnType<typeof useSeen>
  openId: number | null
  link: (id: number) => string
  openConversation: (href: string) => void
  trash: (c: ConversationListItem) => void
  rename: (c: ConversationListItem) => void
  selection: ReadonlySet<number> | null
  setSelection: (next: ReadonlySet<number> | null) => void
}

function RowMark({ c, unread }: { c: ConversationListItem; unread: boolean }) {
  const t = useT()
  const state = c.running ? 'running' : unread ? 'unread' : 'none'
  return (
    <span className={c.running ? 'ui-chat-flying' : 'ui-chat-dot'} data-state={state}>
      {c.running && <Spinner size="sm" />}
      {state !== 'none' && <VisuallyHidden>{t(`conversations.row.${state}`)}</VisuallyHidden>}
    </span>
  )
}

const batch = 50

function canComplete(c: ConversationListItem) {
  return c.role === 'owner' && !c.completed && !c.running && !c.pending_questions && !c.state_unknown
}

export function ConversationRows({
  changed,
  workspace,
  rows,
  title,
  mine,
  seen,
  openId,
  link,
  openConversation,
  trash,
  rename,
  selection,
  setSelection,
}: Props) {
  const t = useT()
  const f = useFormat()
  const { pins, pin, swap } = usePins(workspace)
  const pinnedIds = new Set(mine ? pins : [])
  const groups = mine ? listGroups(rows, seen.state, pins) : [{ name: null, items: rows }]
  const [limits, setLimits] = useState<Record<string, number>>({})
  const selected = selection ? rows.filter((c) => selection.has(c.id)) : []
  const mounted = useMounted()
  const selecting = selection !== null
  const cancel = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (selecting) cancel.current?.focus()
  }, [selecting])
  const [expanded, setExpanded] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const complete = async (targets: ConversationListItem[], completed: boolean) => {
    if (saving) return
    const session = steps(mounted)
    setSaving(true)
    setError(null)
    let saved = 0
    try {
      for (const c of targets) {
        if (!session.ok()) return
        await api(`${ws(workspace)}/conversations/${c.id}/completion`, {
          method: 'PUT',
          body: {
            completed,
            completion_version: c.completion_version ?? 0,
            created_at: c.created_at,
            updated_at: c.updated_at,
          },
        })
        saved++
      }
      if (session.ok() && targets === selected) setSelection(null)
    } catch (e) {
      if (session.ok()) {
        setError(
          saved ? t('conversations.list.partial', { count: f.number(saved), error: errorText(e) }) : errorText(e),
        )
        if (targets === selected) setSelection(new Set(targets.slice(saved).map((c) => c.id)))
      }
    } finally {
      if (session.ok()) {
        setSaving(false)
        changed()
      }
    }
  }
  const toggle = (id: number) => {
    const next = new Set(selection)
    if (!next.delete(id)) next.add(id)
    setSelection(next)
  }
  const [failed, setFailed] = useState(false)
  const apply = (action: () => boolean) => {
    const saved = action()
    setFailed(!saved)
    if (saved) setSelection(null)
  }
  return (
    <div className="ui-chat-rows">
      {mine && (selecting || saving || failed || error) && (
        <div className="ui-chat-selection">
          {failed && <Notice tone="danger">{t('conversations.list.saveFailed')}</Notice>}
          {error && <Notice tone="danger">{error}</Notice>}
          {saving ? (
            <span role="status">{t('app.loading')}</span>
          ) : (
            selecting && (
              <>
                <div className="ui-chat-selection-bar">
                  <span role="status">{t('conversations.list.selected', { count: f.number(selected.length) })}</span>
                  <Button ref={cancel} size="sm" variant="ghost" onClick={() => setSelection(null)}>
                    {t('common.cancel')}
                  </Button>
                </div>
                {selected.length > 0 && (
                  <Toolbar>
                    <Button size="sm" onClick={() => apply(() => seen.mark(selected, false))}>
                      {t('conversations.list.read')}
                    </Button>
                    <Button size="sm" onClick={() => apply(() => seen.mark(selected, true))}>
                      {t('conversations.list.unread')}
                    </Button>
                    {selected.every(canComplete) && (
                      <Button size="sm" onClick={() => complete(selected, true)}>
                        {t('conversations.list.complete')}
                      </Button>
                    )}
                    {selected.every((c) => c.completed) && (
                      <Button size="sm" onClick={() => complete(selected, false)}>
                        {t('conversations.list.reopen')}
                      </Button>
                    )}
                    {selected.some((c) => !pinnedIds.has(c.id)) && (
                      <Button size="sm" onClick={() => apply(() => pin(selected, true))}>
                        {t('conversations.list.pin')}
                      </Button>
                    )}
                    {selected.some((c) => pinnedIds.has(c.id)) && (
                      <Button size="sm" onClick={() => apply(() => pin(selected, false))}>
                        {t('conversations.list.unpin')}
                      </Button>
                    )}
                  </Toolbar>
                )}
              </>
            )
          )}
        </div>
      )}
      {groups.map(({ name, items }) => {
        const key = name ?? 'all'
        const limit = limits[key] ?? batch
        const label = name ? t(`conversations.list.groups.${name}`) : title
        const doneButton = name === 'done' && (
          <Button
            size="sm"
            variant="ghost"
            className="ui-chat-rows-button"
            aria-expanded={expanded}
            icon={expanded ? 'down' : 'chevron-end'}
            onClick={() => setExpanded(!expanded)}
          >
            {t('conversations.list.doneCount', { count: f.number(items.length) })}
          </Button>
        )
        if (doneButton && !expanded) return <div key={key}>{doneButton}</div>
        return (
          <div key={key}>
            {doneButton ||
              (name && (
                <GroupLabel as="h2" className="ui-chat-group">
                  {label}
                </GroupLabel>
              ))}
            <Rows label={label} pane>
              {items.slice(0, limit).map((c, i) => {
                const unread = isUnread(seen.state, c)
                const pinned = pinnedIds.has(c.id)
                const above = pinned && i > 0 ? items[i - 1] : null
                const below =
                  pinned && i + 1 < limit && items[i + 1] && pinnedIds.has(items[i + 1].id) ? items[i + 1] : null
                return (
                  <Row
                    key={c.id}
                    href={link(c.id)}
                    open={openConversation}
                    current={c.id === openId}
                    title={<bdi className={c.parent_id ? 'ui-chat-nested' : undefined}>{conversationListTitle(c)}</bdi>}
                    status={<RowMark c={c} unread={unread} />}
                    actions={
                      selection ? (
                        <Checkbox
                          label={
                            <VisuallyHidden>
                              {t('conversations.list.choose', { name: conversationListTitle(c) })}
                            </VisuallyHidden>
                          }
                          disabled={saving}
                          checked={selection.has(c.id)}
                          onChange={() => toggle(c.id)}
                        />
                      ) : c.role === 'owner' ? (
                        <PaneMore label={t('conversations.moreNamed', { name: conversationListTitle(c) })}>
                          <MenuItem
                            icon="edit"
                            label={t('conversations.renameNamed', { name: conversationListTitle(c) })}
                            onSelect={() => rename(c)}
                          >
                            {t('conversations.rename')}
                          </MenuItem>
                          {mine && (
                            <>
                              {(c.completed || canComplete(c)) && (
                                <MenuItem icon="check" disabled={saving} onSelect={() => complete([c], !c.completed)}>
                                  {t(c.completed ? 'conversations.list.reopen' : 'conversations.list.complete')}
                                </MenuItem>
                              )}
                              <MenuItem
                                icon={unread ? 'read' : 'unread'}
                                onSelect={() => apply(() => seen.mark([c], !unread))}
                              >
                                {t(unread ? 'conversations.list.read' : 'conversations.list.unread')}
                              </MenuItem>
                              <MenuItem icon="pin" onSelect={() => apply(() => pin([c], !pinned))}>
                                {t(pinned ? 'conversations.list.unpin' : 'conversations.list.pin')}
                              </MenuItem>
                              {above && (
                                <MenuItem icon="up" onSelect={() => apply(() => swap(c.id, above.id))}>
                                  {t('conversations.list.up')}
                                </MenuItem>
                              )}
                              {below && (
                                <MenuItem icon="down" onSelect={() => apply(() => swap(c.id, below.id))}>
                                  {t('conversations.list.down')}
                                </MenuItem>
                              )}
                            </>
                          )}
                          <MenuSeparator />
                          <MenuItem
                            icon="trash"
                            tone="danger"
                            disabled={c.running || c.pending_questions > 0 || c.state_unknown}
                            onSelect={() => trash(c)}
                          >
                            {t('conversations.moveToTrash')}
                          </MenuItem>
                        </PaneMore>
                      ) : undefined
                    }
                    detail={
                      <>
                        <AgentBadge conversation={c} />
                        {pinned && <Badge icon="pin">{t('conversations.list.groups.pinned')}</Badge>}
                        {c.state_unchecked && <Badge>{t('conversations.list.unchecked')}</Badge>}
                        {c.state_unknown && <Badge>{t('conversations.list.unknown')}</Badge>}
                        {c.role === 'owner' && c.pending_questions > 0 && (
                          <Badge tone="warning">
                            {c.pending_questions > 1
                              ? t('conversations.row.needsYouMany', { count: c.pending_questions })
                              : t('conversations.row.needsYou')}
                          </Badge>
                        )}
                        {c.model && (
                          <bdi className="ui-chat-row-model" title={`${c.model.provider} / ${c.model.model_id}`}>
                            {cliDefaultName(t, c.model) ?? c.model.model_id}
                          </bdi>
                        )}
                        {c.origin && (
                          <span className="ui-chat-origin">{t(`conversations.origin.${c.origin.kind}`)}</span>
                        )}
                        {c.role !== 'owner' && <span>{t('conversations.sharedBy', { owner: c.owner.name })}</span>}
                        <time dateTime={c.updated_at} title={f.dateTime(c.updated_at)}>
                          {f.relative(c.updated_at)}
                        </time>
                      </>
                    }
                  />
                )
              })}
            </Rows>
            {items.length > limit && (
              <Button
                size="sm"
                variant="ghost"
                className="ui-chat-rows-button"
                onClick={() => setLimits({ ...limits, [key]: limit + batch })}
              >
                {t('conversations.list.more', { group: label })}
              </Button>
            )}
          </div>
        )
      })}
    </div>
  )
}
