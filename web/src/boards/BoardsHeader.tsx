import type { ReactNode } from 'react'
import type { Board, Space } from '../api'
import { useT } from '../i18n'
import { spaceLabel } from '../spaces'
import { Menu, MenuButton, MenuGroup, MenuItem, MenuList, MenuSeparator } from '../ui/Menu'
import { PageHeader } from '../ui/PageHeader'
import { Skeleton } from '../ui/Skeleton'

export interface CardsView {
  archived: boolean
  onArchived: (archived: boolean) => void
}

const PERSONAL_BOARD = 'Personal'

const saysItsSpace = (board: Board | undefined, space: Space) =>
  space.kind === 'private' && (!board || board.name === PERSONAL_BOARD || board.name === spaceLabel(space))

export function BoardsHeader({
  spaces,
  space,
  onSpace,
  boards,
  board,
  onBoard,
  loading = false,
  filters,
  menu,
  add,
}: {
  spaces: Space[] | undefined
  space: Space | undefined
  onSpace: (id: number) => void
  boards: Board[] | undefined
  board: Board | undefined
  onBoard: (id: number) => void
  loading?: boolean
  filters?: ReactNode
  menu?: ReactNode
  add?: ReactNode
}) {
  const t = useT()
  return (
    <PageHeader
      title={board?.name ?? t('shell.sections.boards')}
      titleAction={
        space && (
          <BoardSwitch
            spaces={spaces ?? []}
            space={space}
            onSpace={onSpace}
            boards={boards ?? []}
            board={board}
            onBoard={onBoard}
          />
        )
      }
      actions={
        loading ? (
          <Skeleton shape="block" className="ui-board-actions-wait" />
        ) : (
          (filters || menu || add) && (
            <>
              {filters}
              {menu}
              {add}
            </>
          )
        )
      }
    />
  )
}

function BoardSwitch({
  spaces,
  space,
  onSpace,
  boards,
  board,
  onBoard,
}: {
  spaces: Space[]
  space: Space
  onSpace: (id: number) => void
  boards: Board[]
  board: Board | undefined
  onBoard: (id: number) => void
}) {
  const t = useT()
  const place = saysItsSpace(board, space) ? undefined : spaceLabel(space)
  const otherBoards = boards.length > 1 || (boards.length > 0 && !board)
  const otherSpaces = spaces.length > 1
  if (!otherBoards && !otherSpaces) return place && <span className="ui-board-place">{place}</span>
  const boardItems = boards.map((b) => (
    <MenuItem
      key={b.id}
      icon={b.id === board?.id ? 'check' : undefined}
      onSelect={() => b.id !== board?.id && onBoard(b.id)}
    >
      {b.archived_at ? t('boards.archivedBoard', { name: b.name }) : b.name}
    </MenuItem>
  ))
  return (
    <Menu align="start">
      {place ? (
        <MenuButton
          label={t('boards.switchBoard')}
          full={board ? t('boards.boardInSpace', { board: board.name, space: place }) : place}
          indicator="chevron-updown"
          edge="start"
          className="ui-board-value-button ui-board-place"
          data-board-switch=""
        >
          {place}
        </MenuButton>
      ) : (
        <MenuButton label={t('boards.switchBoard')} icon="chevron-updown" data-board-switch="" />
      )}
      <MenuList>
        {otherBoards &&
          (otherSpaces ? <MenuGroup label={t('boards.boardsGroup')}>{boardItems}</MenuGroup> : boardItems)}
        {otherSpaces && (
          <MenuGroup label={t('boards.spacesGroup')}>
            {spaces.map((s) => (
              <MenuItem
                key={s.id}
                icon={s.id === space.id ? 'check' : undefined}
                onSelect={() => s.id !== space.id && onSpace(s.id)}
              >
                {spaceLabel(s)}
              </MenuItem>
            ))}
          </MenuGroup>
        )}
      </MenuList>
    </Menu>
  )
}

export function BoardMenu({
  board,
  space,
  canWrite,
  archived,
  cards,
  onRename,
  onNew,
  onArchived,
  onArchive,
}: {
  board: Board | undefined
  space: Space | undefined
  canWrite: boolean
  archived: boolean
  cards?: CardsView
  onRename: () => void
  onNew: () => void
  onArchived: (archived: boolean) => void
  onArchive: () => void
}) {
  const t = useT()
  const shared = space?.kind === 'shared'
  const rename = canWrite && board && !board.archived_at
  const archive = canWrite && board?.kind === 'team'
  if (!rename && !(canWrite && shared) && !shared && !archive && !cards) return null
  return (
    <Menu>
      <MenuButton label={t('boards.boardActions')} data-archived-toggle="" />
      <MenuList>
        {rename && (
          <MenuItem icon="edit" onSelect={onRename}>
            {t('boards.rename')}
          </MenuItem>
        )}
        {canWrite && shared && (
          <MenuItem icon="plus" onSelect={onNew}>
            {t('boards.newBoard')}
          </MenuItem>
        )}
        {cards && (
          <MenuItem icon={cards.archived ? 'back' : 'archive'} onSelect={() => cards.onArchived(!cards.archived)}>
            {cards.archived ? t('boards.backToBoard') : t('boards.archivedCards')}
          </MenuItem>
        )}
        {shared && (
          <MenuItem onSelect={() => onArchived(!archived)}>
            {archived ? t('boards.hideArchived') : t('boards.showArchived')}
          </MenuItem>
        )}
        {archive && board && (
          <>
            <MenuSeparator />
            <MenuItem icon="archive" onSelect={onArchive}>
              {board.archived_at ? t('boards.unarchiveBoard') : t('boards.archiveBoard')}
            </MenuItem>
          </>
        )}
      </MenuList>
    </Menu>
  )
}
