import { type RefObject, useCallback, useEffect, useMemo, useRef } from 'react'
import type { Card, Space } from '../api'
import { OpenBesideButton } from '../desk/OpenBesideButton'
import { useT } from '../i18n'
import { useBeforeLeave } from '../router'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Drawer } from '../ui/Drawer'
import { MenuItem, MoreMenu } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { AddParts } from './AddParts'
import { Assignee } from './Assignee'
import { Blocked } from './Blocked'
import { CardDescription } from './CardDescription'
import { Prop, Status } from './CardMeta'
import { useCard } from './card'
import { useCardDrawer } from './cardDrawer'
import { hasPart, mayEditPart, PARTS, type Part, useOpenParts } from './cardParts'
import { DraftsContext, makeDrafts } from './drafts'
import { useFocusKeeper } from './focus'
import { Conversations, Documents } from './Links'
import { Due, Labels } from './Planning'
import { usePeople } from './people'
import { Composer, Thread } from './Thread'

export function CardView({
  url,
  workspace,
  space,
  board,
  canWrite,
  boardRoot,
  recheckAccess,
  moved,
  onChanged,
  onClose,
  leave,
}: {
  url: string
  workspace: number
  space: Space
  board: Card[]
  canWrite: boolean
  boardRoot: RefObject<HTMLDivElement | null>
  recheckAccess: () => void
  moved: Card | null
  onChanged: () => void
  onClose: () => void
  leave: RefObject<(() => Promise<boolean>) | null>
}) {
  const {
    card,
    loadError,
    busy,
    error,
    conflict,
    stopped,
    editing,
    setEditing,
    change,
    takeTheirs,
    addComment,
    patch,
    post,
  } = useCard(url, moved, onChanged, recheckAccess)
  const people = usePeople(workspace, space, canWrite)
  const t = useT()
  const keepFocus = useFocusKeeper()
  const sectionRef = useCardDrawer(boardRoot, keepFocus)
  const held = busy || conflict !== null
  const parts = useOpenParts(card?.version)
  const problem = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (conflict || error) problem.current?.scrollIntoView?.({ block: 'nearest' })
  }, [conflict, error])
  const editable = PARTS.filter((part) => card && mayEditPart(card, part, canWrite))
  const shown = PARTS.filter((part) => card && (hasPart(card, part) || (editable.includes(part) && parts.isOpen(part))))
  const missing = editable.filter((part) => !shown.includes(part))
  const stateParts = shown.filter((part) => part === 'labels' || part === 'blocked')
  const linkParts = shown.filter((part) => part === 'docs' || part === 'conversations')
  const openPart = (part: Part, open: boolean) => {
    parts.setOpen(part, open)
    if (open && (part === 'docs' || part === 'conversations')) recheckAccess()
  }
  const drafts = useMemo(makeDrafts, [])
  const [confirmDialog, confirm] = useConfirm()
  const mayLeave = useCallback(
    async () =>
      !drafts.any() ||
      confirm({
        title: t('boards.discardTitle'),
        body: t('boards.discardBody'),
        confirmLabel: t('boards.discard'),
        tone: 'danger',
      }),
    [drafts, confirm, t],
  )
  useEffect(() => {
    leave.current = mayLeave
    return () => {
      leave.current = null
    }
  }, [leave, mayLeave])
  const close = async () => {
    if (await mayLeave()) onClose()
  }
  useBeforeLeave((go) => {
    if (!drafts.any()) return go()
    void mayLeave().then((ok) => ok && go())
  })
  useEffect(() => {
    const unload = (e: BeforeUnloadEvent) => {
      if (!drafts.any()) return
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', unload)
    return () => window.removeEventListener('beforeunload', unload)
  }, [drafts])

  return (
    <DraftsContext.Provider value={drafts}>
      <Drawer
        open
        onClose={close}
        className="ui-board-drawer"
        sectionRef={sectionRef}
        title={card?.title ?? t('boards.card')}
        headerActions={
          card && (
            <>
              <OpenBesideButton />
              {canWrite && (
                <MoreMenu label={t('boards.cardActions')}>
                  {card.column === 'archived' ? (
                    <MenuItem icon="archive" disabled={held} onSelect={() => change(post('restore'))}>
                      {t('boards.restore')}
                    </MenuItem>
                  ) : (
                    <MenuItem icon="archive" disabled={held} onSelect={() => change(post('archive'))}>
                      {t('boards.archive')}
                    </MenuItem>
                  )}
                </MoreMenu>
              )}
            </>
          )
        }
        footer={canWrite && card && <Composer url={`${url}/comments`} people={people.data} onAdded={addComment} />}
      >
        {loadError && !card && <Notice tone="danger">{loadError}</Notice>}
        {!card && !loadError && <CardSkeleton />}
        {(conflict || error) && (
          <div ref={problem} className="ui-board-problem">
            {conflict && (
              <Notice
                tone="danger"
                action={
                  <div className="ui-board-actions">
                    <Button size="sm" onClick={() => takeTheirs(conflict.current)}>
                      {t('boards.takeTheirs')}
                    </Button>
                    <Button
                      size="sm"
                      variant="danger"
                      disabled={busy}
                      onClick={() => change(conflict.send, conflict.current)}
                    >
                      {t('boards.redoMine')}
                    </Button>
                  </div>
                }
              >
                {t('boards.cardChanged')}
              </Notice>
            )}
            {error && <Notice tone="danger">{error}</Notice>}
          </div>
        )}
        {stopped && <Notice tone="danger">{t('boards.pollStopped', { error: stopped })}</Notice>}
        {card && (
          <>
            <dl className="ui-board-facts">
              <Prop label={t('boards.status')}>
                <Status
                  card={card}
                  canWrite={canWrite}
                  busy={held}
                  onMove={(column) => change(post('move', { column }))}
                />
              </Prop>
              <Prop label={t('boards.assignee')}>
                <Assignee
                  card={card}
                  canWrite={canWrite}
                  people={people.data}
                  busy={held}
                  onSet={(assignee) => change(patch({ assignee }))}
                />
              </Prop>
              <Prop label={t('boards.dueDate')}>
                <Due
                  card={card}
                  canWrite={canWrite}
                  busy={held}
                  onChange={(fields) => change(patch(fields), card, true)}
                />
              </Prop>
            </dl>
            {(stateParts.length > 0 || missing.length > 0) && (
              <dl className="ui-board-props">
                {stateParts.includes('labels') && (
                  <Prop label={t('boards.labels')} part="labels">
                    <Labels
                      card={card}
                      canWrite={canWrite}
                      busy={held}
                      adding={parts.isOpen('labels')}
                      onAdding={(open) => parts.setOpen('labels', open)}
                      onChange={(fields) => change(patch(fields), card, true)}
                    />
                  </Prop>
                )}
                {stateParts.includes('blocked') && (
                  <Prop label={t('boards.blocked')} part="blocked">
                    <Blocked
                      key={`blocked-${card.version}`}
                      card={card}
                      board={board}
                      canWrite={canWrite}
                      busy={held}
                      editing={parts.isOpen('blocked')}
                      onEditing={(open) => parts.setOpen('blocked', open)}
                      onSet={(reason, by) => change(patch({ blocked_reason: reason, blocked_by: by }), card, true)}
                    />
                  </Prop>
                )}
                <AddParts parts={missing} busy={held} onAdd={(part) => openPart(part, true)} />
              </dl>
            )}
            <CardDescription
              card={card}
              canWrite={canWrite}
              editing={editing}
              busy={held}
              onEdit={() => setEditing(true)}
              onSave={(fields) => change(patch(fields))}
              onCancel={() => setEditing(false)}
            />
            {linkParts.length > 0 && (
              <dl className="ui-board-props">
                {linkParts.includes('docs') && (
                  <Prop label={t('boards.documents')} part="docs">
                    <Documents
                      workspace={workspace}
                      space={space.id}
                      card={card}
                      canWrite={canWrite}
                      busy={held}
                      open={parts.isOpen('docs')}
                      onOpen={(open) => openPart('docs', open)}
                      onChange={(fields) => change(patch(fields), card, true)}
                    />
                  </Prop>
                )}
                {linkParts.includes('conversations') && (
                  <Prop label={t('boards.conversations')} part="conversations">
                    <Conversations
                      workspace={workspace}
                      card={card}
                      canWrite={canWrite}
                      busy={held}
                      open={parts.isOpen('conversations')}
                      onOpen={(open) => openPart('conversations', open)}
                      onChange={(fields) => change(patch(fields), card, true)}
                    />
                  </Prop>
                )}
              </dl>
            )}
            <Thread comments={card.comments} />
          </>
        )}
      </Drawer>
      {confirmDialog}
    </DraftsContext.Provider>
  )
}

function CardSkeleton() {
  const t = useT()
  return (
    <div className="ui-board-facts" aria-busy="true">
      <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
      {[55, 65, 50].map((w) => (
        <div key={w} className="ui-board-prop">
          <Skeleton width="40%" />
          <Skeleton width={`${w}%`} />
        </div>
      ))}
    </div>
  )
}
