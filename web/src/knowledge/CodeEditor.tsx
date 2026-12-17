import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands'
import {
  bracketMatching,
  HighlightStyle,
  indentOnInput,
  LanguageDescription,
  syntaxHighlighting,
} from '@codemirror/language'
import { languages } from '@codemirror/language-data'
import { highlightSelectionMatches, search, searchKeymap } from '@codemirror/search'
import { Compartment, EditorState } from '@codemirror/state'
import {
  drawSelection,
  dropCursor,
  EditorView,
  highlightActiveLine,
  highlightActiveLineGutter,
  highlightSpecialChars,
  keymap,
  lineNumbers,
} from '@codemirror/view'
import { tags as t } from '@lezer/highlight'
import { useEffect, useRef } from 'react'

const highlightStyle = HighlightStyle.define([
  { tag: t.heading, fontWeight: '600' },
  { tag: t.strong, fontWeight: '600' },
  { tag: t.emphasis, fontStyle: 'italic' },
  { tag: [t.link, t.url], color: 'var(--color-link)', textDecoration: 'underline' },
  { tag: [t.keyword, t.operatorKeyword, t.modifier], color: 'var(--color-accent)' },
  { tag: [t.string, t.regexp], color: 'var(--color-text-soft)' },
  { tag: [t.number, t.bool, t.null], color: 'var(--color-danger)' },
  { tag: [t.comment, t.quote], color: 'var(--color-text-muted)', fontStyle: 'italic' },
  { tag: [t.propertyName, t.attributeName, t.typeName], color: 'var(--color-text-soft)' },
  { tag: [t.meta, t.labelName], color: 'var(--color-text-muted)' },
])

export function CodeEditor({
  value,
  onChange,
  label,
  filename,
  autoFocus = false,
}: {
  value: string
  onChange: (value: string) => void
  label: string
  filename: string
  autoFocus?: boolean
}) {
  const host = useRef<HTMLDivElement>(null)
  const viewRef = useRef<EditorView | null>(null)
  const last = useRef(value)
  const onChangeRef = useRef(onChange)
  onChangeRef.current = onChange

  useEffect(() => {
    const parent = host.current
    if (!parent) return
    const language = new Compartment()
    const state = EditorState.create({
      doc: last.current,
      extensions: [
        lineNumbers(),
        highlightActiveLineGutter(),
        highlightSpecialChars(),
        history(),
        drawSelection(),
        dropCursor(),
        indentOnInput(),
        bracketMatching(),
        syntaxHighlighting(highlightStyle, { fallback: true }),
        highlightActiveLine(),
        EditorView.lineWrapping,
        EditorState.tabSize.of(2),
        search({ top: true }),
        highlightSelectionMatches(),
        keymap.of([...defaultKeymap, ...searchKeymap, ...historyKeymap, indentWithTab]),
        EditorView.contentAttributes.of({
          'aria-label': label,
          role: 'textbox',
          'aria-multiline': 'true',
          spellcheck: 'true',
          autocapitalize: 'off',
          class: 'kb-code-content',
        }),
        EditorView.updateListener.of((update) => {
          if (!update.docChanged) return
          const next = update.state.doc.toString()
          last.current = next
          onChangeRef.current(next)
        }),
        language.of([]),
      ],
    })
    const view = new EditorView({ state, parent })
    viewRef.current = view
    if (autoFocus) view.focus()

    let disposed = false
    const description = LanguageDescription.matchFilename(languages, filename)
    description?.load().then(
      (support) => {
        if (!disposed) view.dispatch({ effects: language.reconfigure(support) })
      },
      () => {},
    )

    return () => {
      disposed = true
      viewRef.current = null
      view.destroy()
    }
  }, [filename, label, autoFocus])

  useEffect(() => {
    const view = viewRef.current
    if (!view || value === last.current) return
    last.current = value
    view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: value } })
  }, [value])

  return <div ref={host} className="kb-code-editor" />
}
