import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useT } from '../i18n'
import { type BuiltPage, buildPage, isTooLarge } from '../page/buildPage'
import { useNearScreen } from '../svg/nearScreen'
import { CodeBody, CodeFrame, CopyCode, useLanguageName } from '../ui/CodeBlock'
import { Dialog } from '../ui/Dialog'
import { IconButton } from '../ui/IconButton'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { fileName, saveFile } from './saveFile'
import './StaticPage.css'

type View = 'preview' | 'code'
type Known = Pick<BuiltPage, 'title' | 'short' | 'leftOut'>

const ISOLATE = '\u2068'
const END_ISOLATE = '\u2069'
const NOTHING_KNOWN: Known = { title: null, short: false, leftOut: false }

function useBuiltPage(source: string, wanted: boolean): BuiltPage | 'failed' | null {
  const [built, setBuilt] = useState<BuiltPage | 'failed' | null>(null)
  useEffect(() => {
    if (!wanted) return
    const timer = setTimeout(() => setBuilt(buildPage(source) ?? 'failed'))
    return () => {
      clearTimeout(timer)
      setBuilt(null)
    }
  }, [source, wanted])
  return built
}

export const StaticPage = memo(function StaticPage({
  source,
  closed,
  settled,
}: {
  source: string
  closed: boolean
  settled: boolean
}) {
  const t = useT()
  const card = useRef<HTMLElement>(null)
  const hadFocus = useRef(false)
  const [view, setView] = useState<View>('preview')
  const [expanded, setExpanded] = useState(false)
  const [broken, setBroken] = useState<string | null>(null)
  const [known, setKnown] = useState<Known>(NOTHING_KNOWN)
  const tooLarge = useMemo(() => closed && isTooLarge(source), [source, closed])
  const isPage = closed && !tooLarge && broken !== source
  const built = useBuiltPage(source, useNearScreen(card, isPage) && isPage)
  const page = built === 'failed' ? null : built
  const isCode = !isPage || view === 'code'
  const language = useLanguageName(isCode ? 'html' : undefined) ?? 'html'

  useLayoutEffect(() => {
    if (built === 'failed') {
      hadFocus.current = Boolean(card.current?.contains(document.activeElement))
      setBroken(source)
    } else if (built) setKnown(built)
  }, [built, source])
  useLayoutEffect(() => {
    if (isPage || !hadFocus.current) return
    hadFocus.current = false
    card.current?.querySelector('button')?.focus()
  }, [isPage])

  const { title, short, leftOut } = known
  const codeName = t('ui.codeBlock.named', { language })
  const pageName = title
    ? t('conversations.staticPage.named', { name: `${ISOLATE}${title}${END_ISOLATE}` })
    : t('conversations.staticPage.page')
  const download = () => {
    if (page) saveFile(page.markup, `${fileName(title ?? t('conversations.staticPage.fileName')) || 'page'}.html`)
  }
  return (
    <CodeFrame
      ref={card}
      className={isPage ? 'ui-chat-page' : undefined}
      label={isPage ? pageName : codeName}
      head={
        <>
          {isPage ? (
            <SegmentedControl
              size="sm"
              label={t('conversations.staticPage.view')}
              value={view}
              onChange={setView}
              options={[
                { value: 'preview', label: t('conversations.staticPage.preview') },
                { value: 'code', label: t('conversations.staticPage.code') },
              ]}
            />
          ) : (
            <bdi className="ui-code-language">{language}</bdi>
          )}
          <div className="ui-chat-page-actions">
            <CopyCode code={source} />
            {isPage && (
              <>
                <IconButton
                  size="sm"
                  icon="download"
                  label={t('conversations.staticPage.download')}
                  disabled={!page}
                  onClick={download}
                />
                <IconButton
                  size="sm"
                  icon="expand"
                  label={t('conversations.staticPage.expand')}
                  disabled={!page}
                  onClick={() => setExpanded(true)}
                />
              </>
            )}
          </div>
        </>
      }
    >
      {isCode ? (
        <CodeBody code={source} lang="html" settled={settled} label={codeName} />
      ) : (
        <>
          <div className="ui-chat-page-stage" data-short={short ? '' : undefined}>
            {page ? <PageFrame page={page} name={pageName} /> : <Waiting />}
          </div>
          {leftOut && <p className="ui-chat-page-note">{t('conversations.staticPage.leftOut')}</p>}
        </>
      )}
      {isPage && (
        <Dialog open={expanded} onClose={() => setExpanded(false)} title={pageName} size="lg" closeOnOutsidePress>
          <div className="ui-chat-page-large">{page && <PageFrame page={page} name={pageName} />}</div>
        </Dialog>
      )}
    </CodeFrame>
  )
})

function PageFrame({ page, name }: { page: BuiltPage; name: string }) {
  return (
    <iframe className="ui-chat-page-frame" title={name} sandbox="" referrerPolicy="no-referrer" srcDoc={page.markup} />
  )
}

function Waiting() {
  const t = useT()
  return (
    <>
      <Skeleton shape="block" height="100%" />
      <VisuallyHidden>{t('conversations.staticPage.waits')}</VisuallyHidden>
    </>
  )
}
