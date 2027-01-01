import { type Editor, Extension, getMarkRange } from '@tiptap/core'
import { isAllowedUri } from '@tiptap/extension-link'
import { Plugin, PluginKey, type Selection } from '@tiptap/pm/state'
import { Decoration, DecorationSet } from '@tiptap/pm/view'
import type { Box } from '../ui/place'

const ONLY_SCHEME = /^[a-z][a-z0-9+.-]*:\/*$/i

export const acceptsAddress = (address: string) => Boolean(isAllowedUri(address)) && !ONLY_SCHEME.test(address)

interface Span {
  from: number
  to: number
}

export interface LinkTarget extends Span {
  selection: Selection
  href: string | null
}

export function linkTarget(editor: Editor): LinkTarget {
  const { schema, selection } = editor.state
  const { from, to } = selection
  if (!editor.isActive('link')) return { selection, from, to, href: null }
  const href = String(editor.getAttributes('link').href ?? '')
  const range = getMarkRange(selection.$from, schema.marks.link, { href })
  const covers = range && range.from <= from && range.to >= to
  return { selection, from: covers ? range.from : from, to: covers ? range.to : to, href }
}

export const canLink = (editor: Editor) => editor.can().setLink({ href: 'https://taskto.invalid' })

function onTarget(editor: Editor, { from, to, href, selection }: LinkTarget) {
  editor.view.focus()
  const chain = editor.chain().scrollIntoView()
  const back = () =>
    chain
      .command(({ tr }) => {
        tr.setSelection(selection.map(tr.doc, tr.mapping))
        return true
      })
      .run()
  if (href !== null) chain.setTextSelection({ from, to })
  return { chain, back }
}

export function saveLink(editor: Editor, target: LinkTarget, href: string, text: string) {
  if (target.href === null && target.selection.empty) {
    insertLink(editor, href, text || href)
    return
  }
  const { chain, back } = onTarget(editor, target)
  chain.setLink({ href })
  back()
}

export function removeLink(editor: Editor, target: LinkTarget) {
  const { chain, back } = onTarget(editor, target)
  chain.unsetLink()
  back()
}

function insertLink(editor: Editor, href: string, text: string) {
  const { schema, selection, storedMarks } = editor.state
  const around = (storedMarks ?? selection.$from.marks()).filter((mark) => mark.type !== schema.marks.link)
  const linked = schema.marks.link.create({ href }).addToSet(around)
  editor.view.focus()
  editor
    .chain()
    .scrollIntoView()
    .command(({ tr }) => {
      tr.replaceSelectionWith(schema.text(text, linked), false).setStoredMarks(around).setMeta('preventAutolink', true)
      return true
    })
    .run()
}

export function boxAround({ view }: Editor, { from, to }: Span): Box {
  const start = view.coordsAtPos(from, 1)
  const end = view.coordsAtPos(to, -1)
  const top = Math.min(start.top, end.top)
  const height = Math.max(start.bottom, end.bottom) - top
  if (start.bottom <= end.top) {
    const { left, width } = view.dom.getBoundingClientRect()
    return { top, left, width, height }
  }
  const left = Math.min(start.left, end.left)
  return { top, left, width: Math.max(start.right, end.right) - left, height }
}

const marking = new PluginKey<DecorationSet>('linkTarget')

export function markTarget(editor: Editor, span: Span | null) {
  if (!editor.isDestroyed) editor.view.dispatch(editor.state.tr.setMeta(marking, { span }))
}

export const LinkTargetMark = Extension.create({
  name: 'linkTarget',
  addProseMirrorPlugins: () => [
    new Plugin<DecorationSet>({
      key: marking,
      state: {
        init: () => DecorationSet.empty,
        apply(tr, shown) {
          const change: { span: Span | null } | undefined = tr.getMeta(marking)
          if (!change) return shown.map(tr.mapping, tr.doc)
          const { span } = change
          if (!span || span.from === span.to) return DecorationSet.empty
          return DecorationSet.create(tr.doc, [
            Decoration.inline(span.from, span.to, { class: 'kb-visual-link-target' }),
          ])
        },
      },
      props: { decorations: (state) => marking.getState(state) },
    }),
  ],
})
