import { memo, useContext, useDeferredValue, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import type { Doc } from '../api'
import { useT } from '../i18n'
import { Markdown } from '../markdown'
import { Button } from '../ui/Button'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Textarea } from '../ui/Textarea'
import { GuardContext } from './guard'
import { useDraft } from './useDraft'
import { TextDiff } from './VersionDiff'
import './prose.css'

const Preview = memo(function Preview({ text }: { text: string }) {
  return <Markdown text={text} look="document" headingShift={1} headingFloor={2} />
})

const DISCARD_QUESTION = {
  leave: 'knowledge.editor.discardQuestion',
  deleted: 'knowledge.editor.discardDeleted',
  moved: 'knowledge.editor.discardMoved',
} as const

export function Editor({
  url,
  doc,
  onSaved,
  onCancel,
}: {
  url: string
  doc: Doc
  onSaved: () => void
  onCancel: () => void
}) {
  const guard = useContext(GuardContext)
  const { report, saved, dispose, asking, keep } = guard
  const me = useId()
  const { text, setText, message, setMessage, dirty, busy, error, conflict, save, takeTheirs, overwrite } = useDraft(
    url,
    doc,
    () => {
      onSaved()
      saved(me)
    },
  )
  const [tab, setTab] = useState<'write' | 'preview' | 'split'>('write')
  const [wide, setWide] = useState(false)
  const view = !wide && tab === 'split' ? 'write' : tab
  const preview = useDeferredValue(text)
  const [comparing, setComparing] = useState(false)
  const t = useT()
  useEffect(() => {
    report(me, dirty, busy)
  }, [me, dirty, busy, report])
  useEffect(() => () => dispose(me), [me, dispose])

  const form = useRef<HTMLFormElement>(null)
  useLayoutEffect(() => {
    if (!form.current || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(([entry]) => setWide(entry.contentRect.width >= 1120))
    observer.observe(form.current)
    return () => observer.disconnect()
  }, [])
  const area = useRef<HTMLTextAreaElement>(null)
  useLayoutEffect(() => {
    area.current?.focus()
  }, [])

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
    } else form.current?.querySelector<HTMLElement>('input[type="radio"]:checked')?.focus()
  }, [asking])
  const keepEditing = () => {
    backToText.current = true
    keep()
  }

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
        if (!e.repeat && !asking && !busy && !conflict) e.currentTarget.requestSubmit()
      }}
      onSubmit={(e) => {
        e.preventDefault()
        save()
      }}
    >
      <SegmentedControl
        label={t('knowledge.editor.view')}
        size="sm"
        value={view}
        onChange={setTab}
        options={[
          { value: 'write', label: t('knowledge.editor.write') },
          { value: 'preview', label: t('knowledge.editor.preview') },
          ...(wide ? [{ value: 'split' as const, label: t('knowledge.editor.split') }] : []),
        ]}
      />
      <div className="kb-editor-panes" data-split={view === 'split' || undefined}>
        {view !== 'preview' && (
          <Textarea
            ref={area}
            className="kb-editor-text"
            aria-label={t('knowledge.editor.text')}
            value={text}
            rows={18}
            onChange={(e) => setText(e.target.value)}
          />
        )}
        {view !== 'write' && (
          <section
            className="kb-editor-preview"
            aria-label={t('knowledge.editor.preview')}
            tabIndex={view === 'split' ? 0 : undefined}
          >
            <Preview text={view === 'split' ? preview : text} />
          </section>
        )}
      </div>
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
                    disabled={busy}
                    onClick={() => {
                      if (conflict.current) takeTheirs(conflict.current)
                      setComparing(false)
                    }}
                  >
                    {t('knowledge.editor.loadTheirs')}
                  </Button>
                )}
                <Button size="sm" variant="danger" disabled={busy} onClick={() => overwrite(conflict.current)}>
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
          <Button type="submit" variant="primary" loading={busy} disabled={busy || conflict !== null}>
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
