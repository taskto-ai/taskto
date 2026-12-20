import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { Notice } from '../ui/Notice'
import { useSpaceHolds } from './useSpaceHolds'

export function SpaceHoldNote({ workspace, space }: { workspace: number; space: number }) {
  const t = useT()
  const count = useSpaceHolds(workspace, space)
  if (count === 0) return null
  return (
    <Notice tone="warning" title={t('settings.legalHolds.spaceNoteTitle')}>
      <p>{t('settings.legalHolds.spaceNoteBody', { count })}</p>
      <p>
        <Link href={routePath({ workspace, section: 'admin', item: 'legal-holds' })}>
          {t('settings.legalHolds.spaceNoteLink')}
        </Link>
      </p>
    </Notice>
  )
}
