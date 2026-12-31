import {
  lazy,
  memo,
  Suspense,
  useCallback,
  useContext,
  useDeferredValue,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'
import { flushSync } from 'react-dom'
import { ApiError, api, type Doc, errorText } from '../api'
import {
  CHECKLIST_PREFIX,
  type Edit,
  HEADING_PREFIX,
  LIST_PREFIX,
  link as makeLink,
  prefixLines,
  splice,
  wrap,
} from '../apps/markdownEdit'
import { useT } from '../i18n'
import { Markdown, MarkdownImageUrl } from '../markdown'
import { Button } from '../ui/Button'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Spinner } from '../ui/Spinner'
import { Textarea } from '../ui/Textarea'
import type { Change } from './docs'
import { canVisualEdit, encodePath, localImageSrc } from './docs'
import { GuardContext } from './guard'
import { useDraft } from './useDraft'
import { TextDiff } from './VersionDiff'
import './prose.css'

const CodeEditor = lazy(() => import('./CodeEditor').then((m) => ({ default: m.CodeEditor })))
const LazyVisualEditor = lazy(() => import('./VisualEditor').then((m) => ({ default: m.VisualEditor })))

let loadedVisualEditor: typeof import('./VisualEditor').VisualEditor | undefined
const loadVisualEditor = async () => {
  loadedVisualEditor = (await import('./VisualEditor')).VisualEditor
}

const Preview = memo(function Preview({
  text,
  resolveImage,
}: {
  text: string
  resolveImage?: (href: string) => string | null
}) {
  const content = <Markdown text={text} look="document" headingShift={1} headingFloor={2} />
  return resolveImage ? <MarkdownImageUrl.Provider value={resolveImage}>{content}</MarkdownImageUrl.Provider> : content
})

const DISCARD_QUESTION = {
  leave: 'knowledge.editor.discardQuestion',
  deleted: 'knowledge.editor.discardDeleted',
  moved: 'knowledge.editor.discardMoved',
} as const

type View = 'visual' | 'write' | 'preview' | 'split'
type Tool = 'bold' | 'italic' | 'heading' | 'list' | 'checklist' | 'link'

const SOURCE_TOOLS: readonly { tool: Tool; glyph: string }[] = [
  { tool: 'bold', glyph: 'B' },
  { tool: 'italic', glyph: 'I' },
  { tool: 'heading', glyph: 'H' },
  { tool: 'list', glyph: '•' },
  { tool: 'checklist', glyph: '☐' },
  { tool: 'link', glyph: '↗' },
]

function typeInto(el: HTMLTextAreaElement, edit: Edit) {
  const before = el.value
  const { at, removed, insert } = splice(before, edit.text)
  el.focus()
  el.setSelectionRange(at, at + removed)
  const done =
    typeof document.execCommand === 'function' && document.execCommand(insert ? 'insertText' : 'delete', false, insert)
  if (!done || el.value === before) {
    el.setRangeText(insert, at, at + removed, 'end')
    el.dispatchEvent(
      new InputEvent('input', {
        bubbles: true,
        inputType: insert ? 'insertText' : 'deleteContentBackward',
        data: insert || null,
      }),
    )
  }
  el.setSelectionRange(edit.start, edit.end)
}

const IMAGE_MIME_EXT: Record<string, string> = {
  'image/png': '.png',
  'image/jpeg': '.jpg',
  'image/gif': '.gif',
  'image/webp': '.webp',
  'image/avif': '.avif',
}

function safeImageName(file: File): { stem: string; ext: string } {
  const original = file.name || 'image'
  const dot = original.lastIndexOf('.')
  const rawExt = dot > 0 ? original.slice(dot).toLowerCase() : ''
  const ext = /^\.(png|jpe?g|gif|webp|avif)$/i.test(rawExt)
    ? rawExt.replace(/^\.jpeg$/i, '.jpg')
    : (IMAGE_MIME_EXT[file.type.toLowerCase()] ?? '.png')
  const rawStem = dot > 0 ? original.slice(0, dot) : original
  const stem =
    rawStem
      .normalize('NFKC')
      .replace(/[^\p{L}\p{N}._-]+/gu, '-')
      .replace(/^[-.]+|[-.]+$/g, '')
      .slice(0, 60) || 'image'
  return { stem, ext }
}

function EditorLoading() {
  const t = useT()
  return (
    <p className="kb-note" role="status">
      {t('app.loading')}
    </p>
  )
}

export function Editor({
  url,
  doc,
  base,
  path,
  binary = false,
  initialText,
  onSaved,
  onCancel,
}: {
  url: string
  doc: Doc
  base?: string
  path?: string
  binary?: boolean
  initialText?: string
  onSaved: () => void
  onCancel: () => void
}) {
  const guard = useContext(GuardContext)
  const { report, saved, dispose, asking, keep } = guard
  const me = useId()
  const docPath = path ?? doc.path
  const { text, setText, message, setMessage, dirty, busy, error, conflict, save, takeTheirs, overwrite } = useDraft(
    url,
    doc,
    () => {
      onSaved()
      saved(me)
    },
    { binary, initialText },
  )
  const [tab, setTab] = useState<View>('write')
  const [wide, setWide] = useState(false)
  const [refused, setRefused] = useState<string | null>(null)
  const visualSafe = !binary && canVisualEdit(text) && text !== refused
  const visualAllowed = !binary && text !== refused && (visualSafe || tab === 'visual')
  const view = tab === 'split' && !wide ? 'write' : tab === 'visual' && !visualAllowed ? 'write' : tab
  const visualEditor = useRef<typeof loadedVisualEditor | typeof LazyVisualEditor>(undefined)
  if (view === 'visual') visualEditor.current ??= loadedVisualEditor ?? LazyVisualEditor
  const VisualEditor = visualEditor.current
  const preview = useDeferredValue(text)
  const [comparing, setComparing] = useState(false)
  const [imageError, setImageError] = useState<string | null>(null)
  const t = useT()
  const imageBase = base ?? ''
  const resolveImage = useCallback(
    (href: string) => (imageBase === '' ? null : localImageSrc(imageBase, docPath, href)),
    [imageBase, docPath],
  )
  const [uploading, setUploading] = useState(false)
  const [revision, setRevision] = useState(0)

  useEffect(() => {
    report(me, dirty, busy || uploading)
  }, [me, dirty, busy, uploading, report])
  useEffect(() => () => dispose(me), [me, dispose])
  const form = useRef<HTMLFormElement>(null)
  const textNow = useRef(text)
  textNow.current = text
  const measured = useRef(false)
  const area = useRef<HTMLTextAreaElement>(null)
  const typed = useRef(false)
  const firstSelection = useRef<readonly [number, number] | null>(null)
  const focusTextOnMount = useRef(!binary && view === 'write')
  useLayoutEffect(() => {
    if (focusTextOnMount.current) area.current?.focus()
    if (area.current) firstSelection.current = [area.current.selectionStart, area.current.selectionEnd]
  }, [])
  useLayoutEffect(() => {
    if (!form.current || typeof ResizeObserver === 'undefined') return
    let live = true
    const opened = textNow.current
    const openVisual = () => {
      const focus = document.activeElement
      const elsewhere = focus !== area.current && form.current?.contains(focus)
      const [from, to] = firstSelection.current ?? []
      const selected = area.current && (area.current.selectionStart !== from || area.current.selectionEnd !== to)
      if (!live || elsewhere || selected || typed.current || textNow.current !== opened) return
      flushSync(() => setTab((now) => (now === 'write' ? 'visual' : now)))
    }
    const observer = new ResizeObserver(([entry]) => {
      const width = entry.contentRect.width
      setWide(width >= 1120)
      if (measured.current) return
      measured.current = true
      if (!binary && width >= 720 && canVisualEdit(textNow.current)) {
        if (loadedVisualEditor) openVisual()
        else loadVisualEditor().then(openVisual, () => {})
      }
    })
    observer.observe(form.current)
    return () => {
      live = false
      observer.disconnect()
    }
  }, [binary])

  const cursor = useRef<[number, number]>([0, 0])
  const backToText = useRef(false)
  useLayoutEffect(() => {
    if (asking) {
      const ta = area.current
      if (ta) cursor.current = [ta.selectionStart, ta.selectionEnd]
      return
    }
    if (!backToText.current) return
    backToText.current = false
    const ta = area.current
    if (ta) {
      ta.focus()
      ta.setSelectionRange(cursor.current[0], cursor.current[1])
      return
    }
    const visual = form.current?.querySelector<HTMLElement>('.kb-visual-content .ProseMirror')
    if (visual) {
      visual.focus()
      return
    }
    const code = form.current?.querySelector<HTMLElement>('.kb-code-editor .cm-content')
    if (code) {
      code.focus()
      return
    }
    form.current?.querySelector<HTMLElement>('input[type="radio"]:checked')?.focus()
  }, [asking])
  const keepEditing = () => {
    backToText.current = true
    keep()
  }

  const runSource = (tool: Tool) => {
    const el = area.current
    if (!el) return
    const { selectionStart: from, selectionEnd: to, value } = el
    const apply = (edit: Edit) => typeInto(el, edit)
    if (tool === 'bold') apply(wrap(value, from, to, '**', t('apps.markdownInput.boldSample')))
    else if (tool === 'italic') apply(wrap(value, from, to, '_', t('apps.markdownInput.italicSample'), '*'))
    else if (tool === 'heading') apply(prefixLines(value, from, to, HEADING_PREFIX))
    else if (tool === 'list') apply(prefixLines(value, from, to, LIST_PREFIX))
    else if (tool === 'checklist') apply(prefixLines(value, from, to, CHECKLIST_PREFIX))
    else apply(makeLink(value, from, to, t('apps.markdownInput.linkSample'), 'https://'))
  }

  const uploadImage = useCallback(
    async (file: File): Promise<string | null> => {
      setImageError(null)
      if (!base) return null
      const allowed =
        /^image\/(png|jpeg|gif|webp|avif)$/i.test(file.type) || /\.(png|jpe?g|gif|webp|avif)$/i.test(file.name)
      if (!allowed) {
        setImageError(t('knowledge.editor.imageType'))
        return null
      }
      const { stem, ext } = safeImageName(file)
      const folder = docPath.split('/').slice(0, -1).join('/')
      try {
        for (let n = 1; n <= 99; n++) {
          const name = n === 1 ? `${stem}${ext}` : `${stem}-${n}${ext}`
          const target = folder ? `${folder}/${name}` : name
          try {
            await api<Change>(`${base}/docs/${encodePath(target)}`, { method: 'PUT', bytes: file })
            return name
          } catch (err) {
            if (err instanceof ApiError && err.status === 409 && err.code === 'doc_exists') continue
            throw err
          }
        }
        throw new Error('image name not free')
      } catch (err) {
        setImageError(t('knowledge.editor.imageFailed', { error: errorText(err) }))
        return null
      }
    },
    [base, docPath, t],
  )

  const options = [
    ...(visualAllowed ? [{ value: 'visual' as const, label: t('knowledge.editor.visual') }] : []),
    { value: 'write' as const, label: t('knowledge.editor.write') },
    { value: 'preview' as const, label: t('knowledge.editor.preview') },
    ...(wide ? [{ value: 'split' as const, label: t('knowledge.editor.split') }] : []),
  ]

  return (
    <form
      ref={form}
      className="kb-editor"
      aria-label={t('knowledge.editor.label')}
      onKeyDown={(e) => {
        if (
          !(e.ctrlKey || e.metaKey) ||
          e.altKey ||
          e.shiftKey ||
          e.key.toLowerCase() !== 's' ||
          e.nativeEvent.isComposing
        )
          return
        e.preventDefault()
        if (!e.repeat && !asking && !busy && !uploading && !conflict) e.currentTarget.requestSubmit()
      }}
      onSubmit={(e) => {
        e.preventDefault()
        if (!uploading) save()
      }}
    >
      {!binary && (
        <SegmentedControl
          label={t('knowledge.editor.view')}
          size="sm"
          disabled={uploading}
          value={view}
          onChange={setTab}
          options={options}
        />
      )}
      {binary ? (
        <Suspense fallback={<EditorLoading />}>
          <CodeEditor
            key={revision}
            value={text}
            onChange={setText}
            label={t('knowledge.editor.text')}
            filename={docPath}
            autoFocus
          />
        </Suspense>
      ) : (
        <div className="kb-editor-panes" data-split={view === 'split' || undefined}>
          {(view === 'write' || view === 'split') && (
            <div className="kb-editor-source">
              <div className="kb-editor-toolbar" role="toolbar" aria-label={t('knowledge.editor.toolbar')}>
                {SOURCE_TOOLS.map(({ tool, glyph }) => (
                  <Button
                    key={tool}
                    variant="ghost"
                    size="sm"
                    className="kb-editor-tool"
                    aria-label={t(`knowledge.editor.${tool}`)}
                    onClick={() => runSource(tool)}
                  >
                    <span
                      aria-hidden="true"
                      className={`kb-editor-glyph ${tool === 'italic' ? 'kb-editor-glyph-italic' : ''}`}
                    >
                      {glyph}
                    </span>
                  </Button>
                ))}
              </div>
              <Textarea
                ref={area}
                className="kb-editor-text"
                aria-label={t('knowledge.editor.text')}
                value={text}
                rows={18}
                onChange={(e) => {
                  typed.current = true
                  setText(e.target.value)
                }}
                onKeyDown={(e) => {
                  if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey) return
                  const tool = e.key.toLowerCase() === 'b' ? 'bold' : e.key.toLowerCase() === 'i' ? 'italic' : null
                  if (!tool) return
                  e.preventDefault()
                  runSource(tool)
                }}
              />
            </div>
          )}
          {view === 'visual' && VisualEditor && (
            <Suspense fallback={<EditorLoading />}>
              <VisualEditor
                value={text}
                onChange={setText}
                label={t('knowledge.editor.text')}
                resolveImage={resolveImage}
                onUploadImage={uploadImage}
                onUploadingChange={setUploading}
                onUnsupported={(unsupported) => {
                  setRefused(unsupported)
                  setTab('write')
                }}
                autoFocus
              />
            </Suspense>
          )}
          {(view === 'preview' || view === 'split') && (
            <section
              className="kb-editor-preview"
              aria-label={t('knowledge.editor.preview')}
              tabIndex={view === 'split' ? 0 : undefined}
            >
              <Preview text={view === 'split' ? preview : text} resolveImage={resolveImage} />
            </section>
          )}
        </div>
      )}
      {imageError && <Notice tone="danger">{imageError}</Notice>}
      {refused !== null && refused === text && (
        <p className="kb-note" role="status">
          {t('knowledge.editor.visualUnsupported')}
        </p>
      )}
      {uploading && (
        <p className="kb-note" role="status">
          <Spinner size="sm" /> {t('knowledge.editor.uploading')}
        </p>
      )}
      <Field label={t('knowledge.editor.message')}>
        <Input value={message} maxLength={200} onChange={(e) => setMessage(e.target.value)} />
      </Field>
      {comparing && conflict?.current && typeof conflict.current.content === 'string' && (
        <section className="kb-version kb-diff" aria-label={t('knowledge.editor.comparison')}>
          <p className="kb-note">{t('knowledge.editor.comparisonHelp')}</p>
          <TextDiff oldText={conflict.current.content} newText={text} />
        </section>
      )}
      <div className="kb-editor-foot">
        {conflict && (
          <Notice
            tone="danger"
            action={
              <span className="kb-actions">
                {conflict.current && typeof conflict.current.content === 'string' && (
                  <Button size="sm" onClick={() => setComparing((show) => !show)}>
                    {t(comparing ? 'knowledge.editor.hideComparison' : 'knowledge.editor.compare')}
                  </Button>
                )}
                {conflict.current && (
                  <Button
                    size="sm"
                    disabled={busy || uploading}
                    onClick={() => {
                      if (conflict.current) {
                        if (tab === 'visual' && !canVisualEdit(conflict.current.content ?? '')) setTab('write')
                        setRevision((n) => n + 1)
                        takeTheirs(conflict.current)
                      }
                      setComparing(false)
                    }}
                  >
                    {t('knowledge.editor.loadTheirs')}
                  </Button>
                )}
                <Button
                  size="sm"
                  variant="danger"
                  disabled={busy || uploading}
                  onClick={() => overwrite(conflict.current)}
                >
                  {t(conflict.current ? 'knowledge.editor.overwrite' : 'knowledge.editor.saveAgain')}
                </Button>
              </span>
            }
          >
            {t(conflict.current ? 'knowledge.editor.changed' : 'knowledge.editor.gone')}
          </Notice>
        )}
        {error && <Notice tone="danger">{error}</Notice>}
        <div className="kb-actions">
          <Button type="submit" variant="primary" loading={busy} disabled={busy || uploading || conflict !== null}>
            {t('knowledge.editor.save')}
          </Button>
          <Button onClick={() => guard.ask(onCancel)}>{t('common.cancel')}</Button>
        </div>
      </div>
      <ConfirmDialog
        open={asking !== null}
        title={t('knowledge.editor.discardLabel')}
        confirmLabel={t('knowledge.editor.discard')}
        cancelLabel={t('knowledge.editor.keepEditing')}
        tone="danger"
        onConfirm={guard.discard}
        onCancel={keepEditing}
      >
        {asking && t(DISCARD_QUESTION[asking])}
      </ConfirmDialog>
    </form>
  )
}
