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
import { tags } from '@lezer/highlight'
import { useEffect, useRef } from 'react'
import { type Key, useT } from '../i18n'
import { lineEnding } from './docs'
import './CodeEditor.css'

export const SYNTAX_COLORS = {
  link: '--color-link',
  keyword: '--color-info',
  string: '--color-text-soft',
  number: '--color-danger',
  comment: '--color-text-muted',
  property: '--color-text-soft',
  meta: '--color-text-muted',
} as const

const separatorOf = (text: string) => (lineEnding(text) === 'crlf' ? '\r\n' : '\n')

const syntax = (name: keyof typeof SYNTAX_COLORS) => `var(${SYNTAX_COLORS[name]})`

const highlightStyle = HighlightStyle.define([
  { tag: tags.heading, fontWeight: '600' },
  { tag: tags.strong, fontWeight: '600' },
  { tag: tags.emphasis, fontStyle: 'italic' },
  { tag: [tags.link, tags.url], color: syntax('link'), textDecoration: 'underline' },
  { tag: [tags.keyword, tags.operatorKeyword, tags.modifier], color: syntax('keyword'), fontWeight: '600' },
  { tag: [tags.string, tags.regexp], color: syntax('string') },
  { tag: [tags.number, tags.bool, tags.null], color: syntax('number') },
  { tag: [tags.comment, tags.quote], color: syntax('comment'), fontStyle: 'italic' },
  { tag: [tags.propertyName, tags.attributeName, tags.typeName], color: syntax('property') },
  { tag: [tags.meta, tags.labelName], color: syntax('meta') },
])

const PHRASES = {
  Find: 'knowledge.editor.search.find',
  Replace: 'knowledge.editor.search.replace',
  next: 'knowledge.editor.search.next',
  previous: 'knowledge.editor.search.previous',
  all: 'knowledge.editor.search.all',
  'match case': 'knowledge.editor.search.matchCase',
  regexp: 'knowledge.editor.search.regexp',
  'by word': 'knowledge.editor.search.byWord',
  replace: 'knowledge.editor.search.replaceOne',
  'replace all': 'knowledge.editor.search.replaceAll',
  close: 'knowledge.editor.search.close',
  'Go to line': 'knowledge.editor.search.goToLine',
  go: 'knowledge.editor.search.go',
  'current match': 'knowledge.editor.search.currentMatch',
  'on line': 'knowledge.editor.search.onLine',
  'replaced $ matches': 'knowledge.editor.search.replacedMatches',
  'replaced match on line $': 'knowledge.editor.search.replacedOnLine',
  'Selection deleted': 'knowledge.editor.search.selectionDeleted',
  'Control character': 'knowledge.editor.search.controlCharacter',
} as const satisfies Record<string, Key>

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
  const t = useT()
  const phrases = useRef<Record<string, string>>({})
  phrases.current = Object.fromEntries(Object.entries(PHRASES).map(([english, key]) => [english, t(key)]))
  const host = useRef<HTMLDivElement>(null)
  const viewRef = useRef<EditorView | null>(null)
  const last = useRef(value)
  const separator = useRef(separatorOf(value))
  const onChangeRef = useRef(onChange)
  onChangeRef.current = onChange

  useEffect(() => {
    const parent = host.current
    if (!parent) return
    const language = new Compartment()
    const state = EditorState.create({
      doc: last.current,
      extensions: [
        EditorState.phrases.of(phrases.current),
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
          const next = update.state.doc.sliceString(0, update.state.doc.length, separator.current)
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
    separator.current = separatorOf(value)
    view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: value } })
  }, [value])

  return <div ref={host} className="kb-code-editor" />
}
