import { useEffect, useRef } from 'react'
import type { Space, StarterPackItem, StarterPackItemResult, StarterPackResult } from '../api'
import { useT } from '../i18n'
import { boardItem, documentItem, Link, routePath } from '../router'
import { Heading } from '../ui/Heading'
import { stateText } from './starterPacks'

const MADE = new Set(['created', 'adopted'])

export function StarterPackResultView({
  workspace,
  pack,
  result,
  items,
  spaces,
}: {
  workspace: number
  pack: string
  result: StarterPackResult
  items: StarterPackItem[]
  spaces: Space[]
}) {
  const t = useT()
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => heading.current?.focus(), [])
  const planned = new Map(items.map((item) => [item.key, item]))
  const spaceOf = (key: string | undefined) => {
    const name = key ? planned.get(key)?.name.trim().toLowerCase() : undefined
    return spaces.find((space) => space.kind === 'shared' && space.name.trim().toLowerCase() === name)
  }
  const made = result.items.filter((item) => MADE.has(item.state))
  const left = result.items.filter((item) => !MADE.has(item.state))
  const here = (item: string) => routePath({ workspace, section: 'admin', item })
  const madeSpace = made.some((item) => item.kind === 'space')
  const madeSkill = made.some((item) => item.kind === 'skill')
  const nameOf = (item: StarterPackItemResult) => planned.get(item.key)?.name ?? item.key

  const linkFor = (item: StarterPackItemResult) => {
    const entry = planned.get(item.key)
    const space = spaceOf(item.kind === 'space' ? item.key : entry?.parent)
    const name = nameOf(item)
    switch (item.kind) {
      case 'space':
        return {
          href: space ? routePath({ workspace, section: 'knowledge', item: String(space.id) }) : here('spaces'),
          label: t('settings.starterPacks.openSpace', { name }),
        }
      case 'board':
        return {
          href: routePath({ workspace, section: 'boards', ...(space ? { item: boardItem(space.id) } : {}) }),
          label: t('settings.starterPacks.openBoard', { name }),
        }
      case 'glossary':
        return {
          href: space
            ? routePath({ workspace, section: 'knowledge', item: documentItem(space.id, 'glossary.md') })
            : here('spaces'),
          label: t('settings.starterPacks.openGlossary', { name: planned.get(entry?.parent ?? '')?.name ?? name }),
        }
      case 'app':
        return { href: routePath({ workspace, section: 'apps' }), label: t('settings.starterPacks.openApps', { name }) }
      default:
        return null
    }
  }

  return (
    <div className="starter-packs-result">
      <Heading level={3} size="subsection" ref={heading} tabIndex={-1}>
        {t('settings.starterPacks.resultTitle', { pack })}
      </Heading>
      <section aria-labelledby="starter-packs-created" className="starter-packs-group">
        <Heading level={4} size="subsection" id="starter-packs-created">
          {t('settings.starterPacks.resultCreated')}
        </Heading>
        {made.length === 0 ? (
          <p className="settings-muted">{t('settings.starterPacks.resultNone')}</p>
        ) : (
          <ul className="settings-list">
            {made.map((item) => {
              const link = linkFor(item)
              return <li key={item.key}>{link ? <Link href={link.href}>{link.label}</Link> : nameOf(item)}</li>
            })}
          </ul>
        )}
      </section>
      {left.length > 0 && (
        <section aria-labelledby="starter-packs-skipped" className="starter-packs-group">
          <Heading level={4} size="subsection" id="starter-packs-skipped">
            {t('settings.starterPacks.resultSkipped')}
          </Heading>
          <ul className="settings-list">
            {left.map((item) => (
              <li key={item.key}>
                {t('settings.starterPacks.resultReason', {
                  name: nameOf(item),
                  state: stateText(t, item.state, item.reason, item.code),
                })}
              </li>
            ))}
          </ul>
        </section>
      )}
      {(madeSkill || madeSpace) && (
        <section aria-labelledby="starter-packs-next" className="starter-packs-group">
          <Heading level={4} size="subsection" id="starter-packs-next">
            {t('settings.starterPacks.nextTitle')}
          </Heading>
          <ul className="settings-list">
            {madeSkill && (
              <li>
                <Link href={here('skills')}>{t('settings.starterPacks.openSkills')}</Link>
              </li>
            )}
            {madeSpace && (
              <li>
                <Link href={here('spaces')}>{t('settings.starterPacks.addPeople')}</Link>
              </li>
            )}
          </ul>
        </section>
      )}
    </div>
  )
}
