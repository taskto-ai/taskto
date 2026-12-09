import { useT } from '../i18n'
import { Checkbox } from '../ui/Checkbox'
import { Label } from '../ui/Label'
import { Menu, MenuButton, MenuItem, MenuList, MenuSeparator } from '../ui/Menu'
import { Toolbar } from '../ui/Toolbar'

export function BoardFilters({
  labels,
  label,
  onLabel,
  overdueOnly,
  onOverdueOnly,
  filterable,
  archived,
  onArchived,
}: {
  labels: string[]
  label: string
  onLabel: (label: string) => void
  overdueOnly: boolean
  onOverdueOnly: (overdueOnly: boolean) => void
  filterable: boolean
  archived: boolean
  onArchived: (archived: boolean) => void
}) {
  const t = useT()
  const name = t('boards.filterLabel')
  return (
    <>
      <Toolbar label={t('boards.filters')} className="ui-board-filters">
        {filterable && !archived && labels.length > 0 && (
          <Menu align="start">
            <MenuButton label={name}>{label || t('boards.allLabels')}</MenuButton>
            <MenuList>
              <MenuItem icon={label === '' ? 'check' : undefined} onSelect={() => onLabel('')}>
                {t('boards.allLabels')}
              </MenuItem>
              <MenuSeparator />
              {labels.map((l) => (
                <MenuItem key={l} icon={l === label ? 'check' : undefined} onSelect={() => onLabel(l)}>
                  <Label name={l} />
                </MenuItem>
              ))}
            </MenuList>
          </Menu>
        )}
        {filterable && !archived && (
          <Checkbox
            label={t('boards.overdueOnly')}
            checked={overdueOnly}
            onChange={(e) => onOverdueOnly(e.target.checked)}
          />
        )}
        <Checkbox
          label={t('boards.showArchivedCards')}
          checked={archived}
          data-archived-toggle=""
          onChange={(e) => onArchived(e.target.checked)}
        />
      </Toolbar>
      <div className="ui-board-mobile-filters">
        <Menu align="start">
          <MenuButton label={t('boards.filters')} indicator="chevron-down" data-archived-toggle="">
            {t('boards.filterButton')}
            {(label || overdueOnly || archived) && ' •'}
          </MenuButton>
          <MenuList>
            {filterable && !archived && labels.length > 0 && (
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
            {filterable && !archived && (
              <MenuItem checkbox checked={overdueOnly} onSelect={() => onOverdueOnly(!overdueOnly)}>
                {t('boards.overdueOnly')}
              </MenuItem>
            )}
            <MenuItem checkbox checked={archived} onSelect={() => onArchived(!archived)}>
              {t('boards.showArchivedCards')}
            </MenuItem>
          </MenuList>
        </Menu>
      </div>
    </>
  )
}
