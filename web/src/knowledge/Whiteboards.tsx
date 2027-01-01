import { useMemo, useState } from 'react'
import type { Doc } from '../api'
import { useFormat, useLocale, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Icon } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { Menu, MenuButton, MenuItem, MenuList, MenuSeparator } from '../ui/Menu'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { type AgentPrivate, PrivateLock, PrivateMenuItem } from './agentPrivate'
import { docIcon, docLabel, docName, isWhiteboard } from './docs'
import { matchNames } from './matchNames'

export const boardMatches = (doc: Doc, matches: (name: string) => boolean) => matches(docLabel(doc.path))

export const whiteboardsOf = (docs: Doc[] | undefined) => docs?.filter((d) => isWhiteboard(d.path)) ?? []

const folderOf = (path: string) => docLabel(path).split('/').slice(0, -1).join('/')

export function Whiteboards({
  boards,
  current,
  filter = '',
  marks,
  onOpen,
  onNew,
  onMove,
  onDelete,
}: {
  boards: Doc[]
  current: string | undefined
  filter?: string
  marks?: AgentPrivate
  onOpen: (path: string) => void
  onNew?: () => void
  onMove?: (doc: Doc) => void
  onDelete?: (doc: Doc) => void
}) {
  const t = useT()
  const f = useFormat()
  const locale = useLocale()
  const [expanded, setExpanded] = useState(true)
  const [closed, setClosed] = useState({ filter, yes: false })
  if (closed.filter !== filter) setClosed({ filter, yes: false })
  const matches = useMemo(() => matchNames(filter), [filter])
  const open = matches ? !closed.yes : expanded
  const toggle = () => (matches ? setClosed({ filter, yes: open }) : setExpanded(!expanded))
  const sorted = useMemo(() => {
    const collator = new Intl.Collator(locale, { numeric: true })
    return boards
      .filter((d) => !matches || boardMatches(d, matches))
      .sort((a, b) => collator.compare(docName(a.path), docName(b.path)) || (a.path < b.path ? -1 : 1))
  }, [boards, locale, matches])
  if (sorted.length === 0) return null
  return (
    <section className="kb-boards" aria-label={t('knowledge.whiteboards.title')}>
      <div className="ui-pane-row kb-tree-row">
        <Button
          variant="ghost"
          size="sm"
          className="ui-pane-row-open kb-tree-item"
          aria-expanded={open}
          onClick={toggle}
        >
          <Icon name={open ? 'chevron-down' : 'chevron-end'} size={16} />
          <Icon name="whiteboard" size={16} />
          <span className="ui-pane-row-name kb-tree-name">{t('knowledge.whiteboards.title')}</span>
          <span className="kb-tree-count">
            <span aria-hidden="true">{f.number(sorted.length)}</span>
            <VisuallyHidden>{t('knowledge.whiteboards.count', { count: sorted.length })}</VisuallyHidden>
          </span>
        </Button>
        {onNew && <IconButton size="sm" icon="plus" label={t('knowledge.newWhiteboard.label')} onClick={onNew} />}
      </div>
      {open && (
        <ul className="kb-tree" aria-label={t('knowledge.whiteboards.list')}>
          {sorted.map((d) => {
            const folder = folderOf(d.path)
            return (
              <li key={d.path}>
                <div className="ui-pane-row kb-tree-row">
                  <Button
                    variant="ghost"
                    size="sm"
                    className="ui-pane-row-open kb-tree-item kb-board-item"
                    data-path={d.path}
                    aria-current={d.path === current || undefined}
                    onClick={() => onOpen(d.path)}
                  >
                    <Icon name={docIcon(d.path)} size={16} />
                    <span className="kb-board-text">
                      <span className="ui-pane-row-name kb-tree-name">{docName(d.path)}</span>
                      {folder && <span className="kb-board-folder">{folder}</span>}
                    </span>
                    {marks && <PrivateLock state={marks.state(d.path)} shared={marks.shared} />}
                  </Button>
                  {(marks || onMove || onDelete) && (
                    <Menu>
                      <MenuButton
                        label={t('knowledge.private.actions', { name: docName(d.path) })}
                        size="sm"
                        indicator={null}
                      />
                      <MenuList>
                        {marks && <PrivateMenuItem marks={marks} path={d.path} folder={false} />}
                        {onMove && (
                          <MenuItem icon="move" onSelect={() => onMove(d)}>
                            {t('knowledge.doc.move')}
                          </MenuItem>
                        )}
                        {onDelete && (
                          <>
                            {(marks || onMove) && <MenuSeparator />}
                            <MenuItem icon="trash" tone="danger" onSelect={() => onDelete(d)}>
                              {t('knowledge.doc.delete')}
                            </MenuItem>
                          </>
                        )}
                      </MenuList>
                    </Menu>
                  )}
                </div>
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}
