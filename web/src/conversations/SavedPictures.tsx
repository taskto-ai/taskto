import { type ReactNode, useCallback, useState } from 'react'
import { type Space, ws } from '../api'
import { OpenBesideButton } from '../desk/OpenBesideButton'
import { useT } from '../i18n'
import { MarkdownPicture } from '../markdown'
import { documentItem, routePath } from '../router'
import { Button } from '../ui/Button'
import type { TurnFiles } from './cliFiles'
import { useDrawnInline, useMarkDrawnInline } from './drawnInline'
import { SavedPicture } from './SavedPicture'
import { pictureNamed, savedPictures, type TurnPicture } from './turnPictures'

const FIRST_SHOWN = 4

export function SavedPictures({ files, workspace }: { files: TurnFiles; workspace: number }) {
  const t = useT()
  const inline = useDrawnInline()
  const [all, setAll] = useState(false)
  const [failed, setFailed] = useState<ReadonlySet<string>>(new Set())
  const pictures = savedPictures(files, ws(workspace)).filter((p) => !inline.has(p.key))
  const canShow = (p: TurnPicture) => !failed.has(p.key)
  const first = pictures.slice(0, FIRST_SHOWN).filter(canShow)
  const rest = pictures.slice(FIRST_SHOWN).filter(canShow)
  const shown = all ? [...first, ...rest] : first
  if (first.length + rest.length === 0) return null
  return (
    <section className="ui-chat-pictures" aria-label={t('conversations.pictures.label')}>
      {shown.length > 0 && (
        <ul className="ui-chat-pictures-list" data-single={shown.length === 1 || undefined}>
          {shown.map((p) => (
            <li key={p.key}>
              <SavedPicture
                picture={p}
                workspace={workspace}
                onFailed={() => setFailed((was) => new Set(was).add(p.key))}
              >
                <OpenBesideButton
                  href={routePath({ workspace, section: 'knowledge', item: documentItem(p.space, p.path) })}
                  name={p.name}
                />
              </SavedPicture>
            </li>
          ))}
        </ul>
      )}
      {rest.length > 0 && (!all || first.length > 0) && (
        <Button size="sm" aria-expanded={all} onClick={() => setAll(!all)}>
          {all ? t('conversations.pictures.fewer') : t('conversations.pictures.more', { count: rest.length })}
        </Button>
      )}
    </section>
  )
}

function InlinePicture({
  picture,
  workspace,
  label,
  written,
}: {
  picture: TurnPicture
  workspace: number
  label: string
  written: ReactNode
}) {
  const [failed, setFailed] = useState(false)
  useMarkDrawnInline(picture.key)
  if (failed) return written
  return <SavedPicture picture={picture} workspace={workspace} label={label} onFailed={() => setFailed(true)} />
}

export function NamedPictures({
  files,
  workspace,
  spaces,
  children,
}: {
  files: TurnFiles | undefined
  workspace: number
  spaces: ReadonlyMap<number, Space> | undefined
  children: ReactNode
}) {
  const draw = useCallback(
    (href: string, alt: string, written: ReactNode) => {
      const picture = files && pictureNamed(href, files, ws(workspace), spaces)
      if (!picture) return written
      return (
        <InlinePicture
          key={picture.key}
          picture={picture}
          workspace={workspace}
          label={alt === href ? '' : alt}
          written={written}
        />
      )
    },
    [files, workspace, spaces],
  )
  return <MarkdownPicture.Provider value={draw}>{children}</MarkdownPicture.Provider>
}
