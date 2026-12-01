import { useEffect, useId, useRef, useState } from 'react'
import { apiBytes, forAccount } from '../../api'
import { useFormat, useT } from '../../i18n'
import { sameSession, sessionUser } from '../../session'
import { Notice } from '../../ui/Notice'
import { Skeleton } from '../../ui/Skeleton'
import { Tabs, tabPanelProps } from '../../ui/Tabs'
import { isSlides, isSpreadsheet } from '../docs'
import { renderDocx } from './docx'
import { PreviewFrame } from './PreviewFrame'
import { readDeck, renderDeck } from './pptx'
import { readWorkbook, type Workbook } from './xlsx/read'
import { renderSheet, type SheetLabels } from './xlsx/render'
import './preview.css'

export const MAX_PREVIEW_BYTES = 20 * 1000 * 1000

type State =
  | { phase: 'loading' }
  | { phase: 'tooLarge' }
  | { phase: 'failed' }
  | { phase: 'ready'; bytes: ArrayBuffer; workbook: Workbook | null }

export interface FilePreviewProps {
  src: string
  name: string
  size: number
}

export function FilePreview({ src, name, size }: FilePreviewProps) {
  const t = useT()
  const f = useFormat()
  const tooLarge = size > MAX_PREVIEW_BYTES
  const [state, setState] = useState<State>({ phase: 'loading' })
  const [drawn, setDrawn] = useState(false)
  const covers = useRef<string[] | null>([])

  useEffect(() => {
    covers.current = []
    const release = () => {
      const held = covers.current ?? []
      covers.current = null
      for (const url of held) URL.revokeObjectURL(url)
    }
    setDrawn(false)
    if (tooLarge) {
      setState({ phase: 'tooLarge' })
      return release
    }
    setState({ phase: 'loading' })
    const controller = new AbortController()
    const same = sameSession()
    const account = sessionUser()
    apiBytes(src, { signal: controller.signal, ...(account === null ? {} : { headers: forAccount(account) }) })
      .then((bytes) => {
        if (controller.signal.aborted || !same()) return
        if (bytes.byteLength > MAX_PREVIEW_BYTES) {
          setState({ phase: 'tooLarge' })
          return
        }
        if (!isSpreadsheet(name)) {
          setState({ phase: 'ready', bytes, workbook: null })
          return
        }
        readWorkbook(bytes).then(
          (workbook) => {
            if (!controller.signal.aborted && same()) setState({ phase: 'ready', bytes, workbook })
          },
          () => {
            if (!controller.signal.aborted && same()) setState({ phase: 'failed' })
          },
        )
      })
      .catch(() => {
        if (!controller.signal.aborted && same()) setState({ phase: 'failed' })
      })
    return () => {
      controller.abort()
      release()
    }
  }, [src, name, tooLarge])

  if (state.phase === 'tooLarge') {
    return <Notice tone="neutral">{t('knowledge.preview.tooLarge', { size: f.bytes(MAX_PREVIEW_BYTES) })}</Notice>
  }
  if (state.phase === 'failed') return <Notice tone="warning">{t('knowledge.preview.failed')}</Notice>
  const bytes = state.phase === 'ready' ? state.bytes : null
  const workbook = state.phase === 'ready' ? state.workbook : null
  return (
    <div className="kb-preview" aria-busy={!drawn}>
      {!drawn && (
        <div className="kb-preview-loading" role="status" aria-label={t('knowledge.preview.loading')}>
          <Skeleton width="60%" />
          <Skeleton shape="block" height="12rem" />
        </div>
      )}
      {bytes && !workbook && (
        <PreviewFrame
          key={src}
          title={t('knowledge.preview.label', { name })}
          render={(body) => {
            if (!isSlides(name)) return renderDocx(bytes, body)
            return readDeck(bytes).then((deck) => {
              renderDeck(
                deck,
                body,
                name,
                {
                  slide: (n, title) => t('knowledge.preview.slide', { n, title }),
                  untitled: t('knowledge.preview.untitled'),
                  notes: t('knowledge.preview.notes'),
                  cover: t('knowledge.preview.cover'),
                  outline: t('knowledge.preview.outlineNote'),
                  cut: t('knowledge.preview.cut'),
                },
                (url) => {
                  if (covers.current) covers.current.push(url)
                  else URL.revokeObjectURL(url)
                },
              )
            })
          }}
          onRendered={() => setDrawn(true)}
          onFailed={() => setState({ phase: 'failed' })}
          hidden={!drawn}
        />
      )}
      {bytes && workbook && (
        <SheetPreview
          src={src}
          workbook={workbook}
          title={t('knowledge.preview.label', { name })}
          locale={f.locale}
          onRendered={() => setDrawn(true)}
          onFailed={() => setState({ phase: 'failed' })}
          hidden={!drawn}
          labels={{
            sheets: t('knowledge.preview.sheets'),
            cutSheets: t('knowledge.preview.cutSheets'),
            truncated: (rows, cols) => t('knowledge.preview.truncated', { rows, cols }),
            formulas: t('knowledge.preview.formulasNote'),
          }}
        />
      )}
    </div>
  )
}

interface SheetPreviewProps {
  src: string
  workbook: Workbook
  title: string
  locale: string
  hidden: boolean
  onRendered: () => void
  onFailed: () => void
  labels: SheetLabels & { sheets: string; cutSheets: string }
}

function SheetPreview({ src, workbook, title, locale, hidden, onRendered, onFailed, labels }: SheetPreviewProps) {
  const [at, setAt] = useState(0)
  const base = useId()
  const index = Math.min(at, workbook.sheets.length - 1)
  const items = workbook.sheets.map((sheet, sheetAt) => ({ id: String(sheetAt), label: sheet.name }))
  return (
    <>
      {workbook.cutSheets && <p className="kb-preview-cut">{labels.cutSheets}</p>}
      {items.length > 1 && (
        <Tabs
          label={labels.sheets}
          id={base}
          items={items}
          value={String(index)}
          onChange={(id) => setAt(Number(id))}
        />
      )}
      <div {...tabPanelProps(base, String(index))}>
        <PreviewFrame
          key={`${src}#${index}#${locale}`}
          title={title}
          render={(body) => {
            renderSheet(workbook.sheets[index], workbook, body, locale, labels)
            return Promise.resolve()
          }}
          onRendered={onRendered}
          onFailed={onFailed}
          hidden={hidden}
        />
      </div>
    </>
  )
}
