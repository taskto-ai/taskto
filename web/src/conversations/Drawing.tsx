import { type CSSProperties, memo, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useT } from '../i18n'
import { describeSvg } from '../svg/describeSvg'
import type { DrawableSvg } from '../svg/drawableSvg'
import { useNearScreen } from '../svg/nearScreen'
import { DrawnSvg } from '../svg/SvgPicture'
import { useDrawnSvg } from '../svg/useDrawnSvg'
import { CodeBody, CodeFrame, CopyCode, useLanguageName } from '../ui/CodeBlock'
import { Dialog } from '../ui/Dialog'
import { IconButton } from '../ui/IconButton'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import './Drawing.css'

export const DRAWING_LIMITS = { maxBytes: 200_000, maxMarks: 8000 }
const MAX_FILE_NAME = 60
const NOT_IN_A_NAME = /[\\/:*?"<>|\p{C}]+/gu

type View = 'preview' | 'code'

export const Drawing = memo(function Drawing({
  source,
  lang,
  finished,
}: {
  source: string
  lang: string
  finished: boolean
}) {
  const t = useT()
  const frame = useRef<HTMLElement>(null)
  const [view, setView] = useState<View>('preview')
  const [expanded, setExpanded] = useState(false)
  const [broken, setBroken] = useState<string | null>(null)
  const hadFocus = useRef(false)
  const failed = broken === source
  const language = useLanguageName(failed || view === 'code' ? lang : undefined) ?? lang
  const { label, size } = useMemo(() => describeSvg(source), [source])
  const near = useNearScreen(frame, finished && !failed)
  const drawn = useDrawnSvg(source, near, DRAWING_LIMITS)
  const picture = drawn === 'failed' ? null : drawn

  const fail = () => {
    hadFocus.current = Boolean(frame.current?.contains(document.activeElement)) || expanded
    setExpanded(false)
    setBroken(source)
  }
  useLayoutEffect(() => {
    if (!failed || !hadFocus.current) return
    hadFocus.current = false
    frame.current?.querySelector('button')?.focus()
  }, [failed])

  const codeName = t('ui.codeBlock.named', { language })
  const name = label ?? t('conversations.reply.drawing')
  const code = <CodeBody code={source} lang={lang} settled={finished || failed} label={codeName} />
  if (failed) {
    return (
      <CodeFrame
        ref={frame}
        label={codeName}
        head={
          <>
            <bdi className="ui-code-language">{language}</bdi>
            <CopyCode code={source} />
          </>
        }
      >
        {code}
      </CodeFrame>
    )
  }
  const place = size
    ? ({ '--drawing-width': `${size.width}px`, '--drawing-ratio': size.width / size.height } as CSSProperties)
    : undefined
  return (
    <CodeFrame
      ref={frame}
      className="ui-chat-drawing"
      label={label ? t('conversations.reply.drawingNamed', { name: label }) : name}
      head={
        <>
          <SegmentedControl
            size="sm"
            label={t('conversations.reply.view')}
            value={view}
            onChange={setView}
            options={[
              { value: 'preview', label: t('conversations.reply.preview') },
              { value: 'code', label: t('conversations.reply.code') },
            ]}
          />
          <div className="ui-chat-drawing-actions">
            <CopyCode code={source} />
            <IconButton
              size="sm"
              icon="download"
              label={t('conversations.reply.download')}
              disabled={!picture}
              onClick={() => picture && download(picture, label ?? t('conversations.reply.fileName'))}
            />
            <IconButton
              size="sm"
              icon="expand"
              label={t('conversations.reply.expand')}
              disabled={!picture}
              onClick={() => setExpanded(true)}
            />
          </div>
        </>
      }
    >
      {view === 'code' ? (
        code
      ) : (
        <div className="ui-chat-drawing-stage">
          <div className="ui-chat-drawing-place" style={place} data-sized={size ? '' : undefined}>
            {picture ? (
              <DrawnSvg picture={picture} label={name} loading={<Waiting />} failed={<Failed onFailed={fail} />} />
            ) : (
              <Waiting said={finished ? undefined : t('conversations.reply.drawingWaits')} />
            )}
          </div>
        </div>
      )}
      {drawn === 'failed' && <Failed onFailed={fail} />}
      <Dialog open={expanded} onClose={() => setExpanded(false)} title={name} size="lg" closeOnOutsidePress>
        <div className="ui-chat-drawing-large">
          {picture && (
            <DrawnSvg
              picture={picture}
              label={name}
              loading={<Skeleton shape="block" height="12rem" />}
              failed={<Failed onFailed={fail} />}
            />
          )}
        </div>
      </Dialog>
    </CodeFrame>
  )
})

function Waiting({ said }: { said?: string }) {
  return (
    <div className="ui-chat-drawing-waiting">
      <Skeleton shape="block" />
      {said && <VisuallyHidden>{said}</VisuallyHidden>}
    </div>
  )
}

function Failed({ onFailed }: { onFailed: () => void }) {
  const tell = useRef(onFailed)
  useLayoutEffect(() => tell.current(), [])
  return null
}

function download({ src }: DrawableSvg, name: string) {
  const letters = Array.from(
    name
      .replace(NOT_IN_A_NAME, ' ')
      .replace(/\s+/g, ' ')
      .replace(/^[\s.]+/, ''),
  )
  const file = letters
    .slice(0, MAX_FILE_NAME)
    .join('')
    .replace(/[\s.…]+$/, '')
  const url = URL.createObjectURL(
    new Blob([Uint8Array.from(atob(src.slice(src.indexOf(',') + 1)), (c) => c.charCodeAt(0))], {
      type: 'application/octet-stream',
    }),
  )
  const link = document.createElement('a')
  link.href = url
  link.download = `${file || 'drawing'}.svg`
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}
