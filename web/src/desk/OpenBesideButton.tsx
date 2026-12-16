import { useT } from '../i18n'
import { useOpenBeside, usePlacePath } from '../router'
import { IconButton } from '../ui/IconButton'

export function OpenBesideButton({ href, name }: { href?: string; name?: string }) {
  const t = useT()
  const path = usePlacePath()
  const { beside, available } = useOpenBeside()
  if (!available) return null
  return (
    <IconButton
      icon="split"
      label={name ? t('desk.openBesideNamed', { name }) : t('desk.openBeside')}
      onClick={() => beside(href ?? path)}
    />
  )
}
