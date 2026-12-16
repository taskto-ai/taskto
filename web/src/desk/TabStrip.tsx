import type { KeyboardEvent, MouseEvent, ReactNode } from 'react'
import { useT } from '../i18n'
import { IconButton } from '../ui/IconButton'
import { keyboardHint } from '../ui/keyboardHint'
import { Menu, MenuButton, MenuGroup, MenuItem, MenuList, MenuSeparator } from '../ui/Menu'
import { isRtl, moveTo } from '../ui/Tabs'
import type { Side } from './layout'
import type { DeskMoves, Target } from './moves'
import type { PaneControls } from './paneView'
import '../ui/Tabs.css'

export const tabDomId = (id: string) => `desk-tab-${id}`
export const panelDomId = (group: string) => `desk-panel-${group}`
export const FOCUSED_PANE = '.desk-pane[data-focused="true"]'
export const SELECTED_TAB = '.desk-pane[data-focused="true"] [role="tab"][aria-selected="true"]'

const ARROW_SIDE: Record<string, [Side, Side]> = {
  ArrowLeft: ['inline-start', 'inline-end'],
  ArrowRight: ['inline-end', 'inline-start'],
  ArrowUp: ['block-start', 'block-start'],
  ArrowDown: ['block-end', 'block-end'],
}

const openMenuOf = (e: MouseEvent<HTMLElement>) => {
  e.preventDefault()
  e.currentTarget.querySelector<HTMLElement>('[aria-haspopup="menu"]')?.click()
}

function TabMenuItems({
  group,
  tab,
  index,
  moves,
  alone,
  onClose,
  onCloseOthers,
}: {
  group: string
  tab: string
  index: number
  moves: DeskMoves
  alone: boolean
  onClose: () => void
  onCloseOthers: () => void
}) {
  const t = useT()
  const to = (target: Target) => ({
    disabled: moves.check(tab, target) !== 'ok',
    onSelect: () => moves.move(tab, target),
  })
  return (
    <>
      <MenuItem {...to({ kind: 'step', step: 'next' })}>{t('desk.moveNext')}</MenuItem>
      <MenuItem {...to({ kind: 'step', step: 'previous' })}>{t('desk.movePrevious')}</MenuItem>
      <MenuItem {...to({ kind: 'pane', group, index: index - 1 })}>{t('desk.moveEarlier')}</MenuItem>
      <MenuItem {...to({ kind: 'pane', group, index: index + 2 })}>{t('desk.moveLater')}</MenuItem>
      <MenuItem {...to({ kind: 'split', group, side: 'inline-end' })}>{t('desk.splitSide')}</MenuItem>
      <MenuItem {...to({ kind: 'split', group, side: 'inline-start' })}>{t('desk.splitOtherSide')}</MenuItem>
      <MenuItem {...to({ kind: 'split', group, side: 'block-end' })}>{t('desk.splitDown')}</MenuItem>
      <MenuItem {...to({ kind: 'split', group, side: 'block-start' })}>{t('desk.splitUp')}</MenuItem>
      <MenuSeparator />
      <MenuItem onSelect={onCloseOthers} disabled={alone}>
        {t('desk.closeOthers')}
      </MenuItem>
      <MenuItem onSelect={onClose}>{t('desk.close')}</MenuItem>
      <MenuSeparator />
      <div role="presentation" className={keyboardHint('desk-tab-menu-help')}>
        {t('desk.shortcuts')}
      </div>
    </>
  )
}

export function TabStrip({
  terminal,
  group,
  tabs,
  active,
  closable,
  moves,
  onActivate,
  onClose,
  onCloseOthers,
  onNew,
  controls,
  onBrowser,
  onSplit,
}: {
  terminal?: ReactNode
  group: string
  tabs: { id: string; title: string }[]
  active: string
  closable: boolean
  moves: DeskMoves
  onActivate: (id: string) => void
  onClose: (id: string) => void
  onCloseOthers: (id: string) => void
  controls?: PaneControls
  onBrowser: () => void
  onNew: () => void
  onSplit: (axis: 'row' | 'column') => void
}) {
  const t = useT()
  const { drag } = moves
  const hover = drag.hover?.group === group ? drag.hover : null
  const tuckedAway = (selected: boolean) => moves.crowded && !(moves.touch && selected)
  const mark = (at: number | 'end') => (hover?.at === at ? (at === 'end' ? 'end' : 'before') : undefined)

  const keyDown = (e: KeyboardEvent<HTMLButtonElement>, id: string, index: number) => {
    const rtl = isRtl(e.currentTarget)
    if (e.altKey && e.shiftKey && !e.ctrlKey && !e.metaKey && ARROW_SIDE[e.key]) {
      e.preventDefault()
      moves.move(id, { kind: 'edge', side: ARROW_SIDE[e.key][rtl ? 1 : 0] })
      return
    }
    if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return
    if (e.key === 'Delete' && closable) {
      e.preventDefault()
      onClose(id)
      return
    }
    const to = moveTo(e.key, index, tabs.length, rtl)
    if (to === null) return
    e.preventDefault()
    document.getElementById(tabDomId(tabs[to].id))?.focus()
  }

  return (
    <div
      className="desk-strip"
      data-drop={mark('end')}
      data-refused={hover?.at === 'end' && hover.refused ? true : undefined}
      onDragOver={(e) => drag.overEnd(e, group)}
      onDrop={(e) => drag.dropAtEnd(e, group)}
    >
      <div className="desk-tabs" role="tablist" aria-label={t('desk.tabs')}>
        {tabs.map((tab, i) => {
          const selected = tab.id === active
          return (
            <div
              key={tab.id}
              className="desk-tab"
              role="presentation"
              draggable={closable}
              data-selected={selected || undefined}
              data-drop={mark(i)}
              data-refused={hover?.at === i && hover.refused ? true : undefined}
              onDragStart={(e) => drag.start(e, tab.id)}
              onDragEnd={drag.end}
              onDragOver={(e) => drag.overTab(e, group, i)}
              onDrop={(e) => drag.dropOnTab(e, group, i)}
              onContextMenu={closable ? openMenuOf : undefined}
            >
              <button
                type="button"
                role="tab"
                id={tabDomId(tab.id)}
                aria-selected={selected}
                aria-controls={selected ? panelDomId(group) : undefined}
                tabIndex={selected ? 0 : -1}
                className="ui-tab desk-tab-button"
                onClick={() => onActivate(tab.id)}
                onKeyDown={(e) => keyDown(e, tab.id, i)}
              >
                <span className="ui-tab-label">{tab.title}</span>
              </button>
              {closable && (
                <>
                  <Menu align="start">
                    <MenuButton
                      icon="chevron-down"
                      size="sm"
                      label={t('desk.tabMenu', { title: tab.title })}
                      className={tuckedAway(selected) ? 'desk-tab-menu desk-tab-menu-hidden' : 'desk-tab-menu'}
                      tabIndex={tuckedAway(selected) ? -1 : undefined}
                      onFocus={
                        tuckedAway(selected) ? () => document.getElementById(tabDomId(tab.id))?.focus() : undefined
                      }
                    />
                    <MenuList>
                      <TabMenuItems
                        group={group}
                        tab={tab.id}
                        index={i}
                        moves={moves}
                        alone={tabs.length === 1}
                        onClose={() => onClose(tab.id)}
                        onCloseOthers={() => onCloseOthers(tab.id)}
                      />
                    </MenuList>
                  </Menu>
                  <IconButton
                    icon="close"
                    size="sm"
                    label={t('desk.closeTab', { title: tab.title })}
                    className="desk-tab-close"
                    tabIndex={selected ? 0 : -1}
                    onClick={() => onClose(tab.id)}
                  />
                </>
              )}
            </div>
          )
        })}
      </div>
      <div className="desk-strip-actions">
        {terminal}
        <IconButton icon="plus" size="sm" label={t('desk.newTab')} onClick={onNew} />
        <IconButton icon="split" size="sm" label={t('desk.splitSide')} onClick={() => onSplit('row')} />
        <IconButton icon="rows" size="sm" label={t('desk.splitBelow')} onClick={() => onSplit('column')} />
        <Menu>
          <MenuButton size="sm" label={t('desk.paneMenu')} />
          <MenuList>
            <MenuItem icon="browser" onSelect={onBrowser}>
              {t('desk.browserTab')}
            </MenuItem>
            <MenuItem icon="split" onSelect={() => onSplit('row')}>
              {t('desk.splitSide')}
            </MenuItem>
            <MenuItem icon="rows" onSelect={() => onSplit('column')}>
              {t('desk.splitBelow')}
            </MenuItem>
            {controls && (
              <>
                <MenuItem onSelect={() => controls.act(controls.maximized ? 'restore' : 'maximize')}>
                  {t(controls.maximized ? 'desk.restorePanes' : 'desk.maximize')}
                </MenuItem>
                <MenuItem onSelect={() => controls.act('collapse')}>{t('desk.collapse')}</MenuItem>
                <MenuItem onSelect={() => controls.act('keep')}>{t('desk.closeOtherPanes')}</MenuItem>
                <MenuItem onSelect={() => controls.act('close')}>{t('desk.closePane')}</MenuItem>
              </>
            )}
            <MenuSeparator />
            <MenuGroup label={t('desk.tabs')}>
              {tabs.map((tab) => (
                <MenuItem
                  key={tab.id}
                  checked={tab.id === active}
                  onSelect={() => {
                    onActivate(tab.id)
                    requestAnimationFrame(() => document.getElementById(tabDomId(tab.id))?.focus())
                  }}
                >
                  <bdi>{tab.title}</bdi>
                </MenuItem>
              ))}
            </MenuGroup>
          </MenuList>
        </Menu>
      </div>
    </div>
  )
}
