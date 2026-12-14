import { useT } from '../i18n'
import { useOpenBeside, usePlacePath } from '../router'
import { IconButton } from '../ui/IconButton'
import { MenuItem } from '../ui/Menu'

export function OpenBesideButton() {
  const t = useT()
  const path = usePlacePath()
  const { beside, available } = useOpenBeside()
  if (!available) return null
  return <IconButton icon="split" label={t('desk.openBeside')} onClick={() => beside(path)} />
}

export function OpenBesideItem() {
  const t = useT()
  const path = usePlacePath()
  const { beside } = useOpenBeside()
  return (
    <MenuItem icon="split" onSelect={() => beside(path)}>
      {t('desk.openBeside')}
    </MenuItem>
  )
}
