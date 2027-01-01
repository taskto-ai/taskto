import { Extension } from '@tiptap/core'
import { Table } from '@tiptap/extension-table'
import { DOMParser, type Node, type Schema } from '@tiptap/pm/model'
import { Plugin } from '@tiptap/pm/state'
import { Decoration, DecorationSet } from '@tiptap/pm/view'
import { numericColumns } from '../markdown'

const classed = (name: string) => ({ HTMLAttributes: { class: `ui-prose-${name}` } })

export const READING_BLOCKS = {
  heading: classed('heading'),
  paragraph: classed('p'),
  bulletList: classed('list'),
  orderedList: classed('list'),
  blockquote: classed('quote'),
  code: classed('code'),
  codeBlock: classed('pre'),
  horizontalRule: classed('rule'),
}

export const READING_LINK = classed('link')
export const READING_TASK_LIST = classed('list')
export const READING_TASK = classed('task')

export const ReadingTable = Table.extend({
  renderHTML(props) {
    const table = this.parent?.(props)
    return ['div', { class: 'ui-prose-table' }, table ?? ['table', 0]]
  },
})

const cellsOf = (row: Node) => Array.from({ length: row.childCount }, (_, i) => row.child(i))

function numericCells(table: Node, at: number): Decoration[] {
  const [head, ...rows] = cellsOf(table)
  const numeric = numericColumns({
    align: cellsOf(head).map((cell) => cell.attrs.align),
    head: cellsOf(head).map((cell) => cell.textContent),
    rows: rows.map((row) => cellsOf(row).map((cell) => cell.textContent)),
  })
  const found: Decoration[] = []
  table.forEach((row, rowAt) => {
    row.forEach((cell, cellAt, column) => {
      const from = at + 1 + rowAt + 1 + cellAt
      if (numeric[column]) found.push(Decoration.node(from, from + cell.nodeSize, { 'data-numeric': 'true' }))
    })
  })
  return found
}

function softBreaks(text: string, at: number): Decoration[] {
  return [...text.matchAll(/\n/g)].map(({ index }) =>
    Decoration.inline(at + index, at + index + 1, { class: 'kb-visual-soft-break' }),
  )
}

export function readingDecorations(doc: Node): DecorationSet {
  const found: Decoration[] = []
  doc.descendants((node, at, parent) => {
    if (node.type.name === 'table') found.push(...numericCells(node, at))
    if (node.isText && !parent?.type.spec.code) found.push(...softBreaks(node.text ?? '', at))
  })
  return DecorationSet.create(doc, found)
}

class LineKeepingParser extends DOMParser {
  override parse(...[dom, options]: Parameters<DOMParser['parse']>) {
    return super.parse(dom, { ...options, preserveWhitespace: 'full' })
  }
}

const keepingLines = (schema: Schema) => new LineKeepingParser(schema, DOMParser.fromSchema(schema).rules)

export const ReadingLook = Extension.create({
  name: 'readingLook',
  addProseMirrorPlugins() {
    return [
      new Plugin<DecorationSet>({
        state: {
          init: (_, state) => readingDecorations(state.doc),
          apply: (tr, shown) => (tr.docChanged ? readingDecorations(tr.doc) : shown),
        },
        props: {
          domParser: keepingLines(this.editor.schema),
          clipboardParser: DOMParser.fromSchema(this.editor.schema),
          decorations(state) {
            return this.getState(state)
          },
        },
      }),
    ]
  },
})
