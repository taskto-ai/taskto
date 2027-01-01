import { type RefObject, useLayoutEffect } from 'react'
import { useFormat, useT } from '../i18n'
import { Label } from '../ui/Label'
import { Menu, MenuButton, MenuItem, MenuList, MenuSeparator } from '../ui/Menu'

export function BoardFilters({
  boardRoot,
  labels,
  label,
  onLabel,
  overdueOnly,
  onOverdueOnly,
}: {
  boardRoot: RefObject<HTMLDivElement | null>
  labels: string[]
  label: string
  onLabel: (label: string) => void
  overdueOnly: boolean
  onOverdueOnly: (overdueOnly: boolean) => void
}) {
  const t = useT()
  const f = useFormat()
  useLayoutEffect(
    () => () => {
      const board = boardRoot.current
      const active = document.activeElement
      if (active?.hasAttribute('data-board-filter') && board?.contains(active))
        board.querySelector<HTMLElement>('[data-archived-toggle]')?.focus()
    },
    [boardRoot],
  )
  const on = (label ? 1 : 0) + (overdueOnly ? 1 : 0)
  return (
    <Menu>
      <MenuButton label={t('boards.filters')} indicator="chevron-down" edge="start" data-board-filter="">
        {on > 0 ? t('boards.filterButtonOn', { count: f.number(on) }) : t('boards.filterButton')}
      </MenuButton>
      <MenuList>
        {labels.length > 0 && (
          <>
            <MenuItem checked={label === ''} onSelect={() => onLabel('')}>
              {t('boards.allLabels')}
            </MenuItem>
            {labels.map((l) => (
              <MenuItem key={l} checked={l === label} onSelect={() => onLabel(l)}>
                <Label name={l} />
              </MenuItem>
            ))}
            <MenuSeparator />
          </>
        )}
        <MenuItem checkbox checked={overdueOnly} onSelect={() => onOverdueOnly(!overdueOnly)}>
          {t('boards.overdueOnly')}
        </MenuItem>
        {on > 0 && (
          <>
            <MenuSeparator />
            <MenuItem
              onSelect={() => {
                onLabel('')
                onOverdueOnly(false)
              }}
            >
              {t('boards.clearFilters')}
            </MenuItem>
          </>
        )}
      </MenuList>
    </Menu>
  )
}
