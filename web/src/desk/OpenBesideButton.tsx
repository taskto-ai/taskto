import { useT } from '../i18n'
import { useOpenBeside, usePlacePath } from '../router'
import { IconButton } from '../ui/IconButton'

export function OpenBesideButton() {
  const t = useT()
  const path = usePlacePath()
  const { beside, available } = useOpenBeside()
  if (!available) return null
  return <IconButton icon="split" label={t('desk.openBeside')} onClick={() => beside(path)} />
}
