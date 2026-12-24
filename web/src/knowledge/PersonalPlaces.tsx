import type { Space } from '../api'
import { sourcePath, sourceRoute } from '../files/FilesPage'
import { useFileSources } from '../files/sources'
import { useT } from '../i18n'
import { routePath } from '../router'
import { ButtonLink } from '../ui/Button'

export function PersonalPlaces({
  workspace,
  spaces,
  current,
  onOpen,
}: {
  workspace: number
  spaces: Space[]
  current?: { item?: string }
  onOpen: () => void
}) {
  const t = useT()
  const { sources } = useFileSources(workspace, spaces)
  const here = current && String(sourceRoute(workspace, current.item)?.id ?? 'mine')
  const places = [
    { key: 'mine', name: t('files.mine.title'), href: routePath({ workspace, section: 'files' }) },
    ...(sources ?? []).map((source) => ({
      key: String(source.id),
      name: source.display_name,
      href: sourcePath(workspace, source.id) ?? routePath({ workspace, section: 'files' }),
    })),
  ]
  return (
    <nav aria-label={t('files.places')}>
      <ul className="kb-tree">
        {places.map((place) => (
          <li key={place.key}>
            <ButtonLink
              variant="ghost"
              size="sm"
              icon="folder"
              className="kb-tree-item"
              href={place.href}
              aria-current={place.key === here ? 'page' : undefined}
              onClick={onOpen}
            >
              <span className="kb-tree-name">{place.name}</span>
            </ButtonLink>
          </li>
        ))}
      </ul>
    </nav>
  )
}
