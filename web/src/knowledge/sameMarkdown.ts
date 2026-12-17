import { isValidElement, type ReactNode } from 'react'
import { type Block, inline, parseBlocks } from '../markdown'

function flat(node: ReactNode, out: ReactNode[] = []): ReactNode[] {
  if (Array.isArray(node)) {
    for (const child of node) flat(child, out)
  } else if (typeof node === 'string' || typeof node === 'number') {
    const last = out.length - 1
    if (typeof out[last] === 'string') out[last] = `${out[last]}${node}`
    else out.push(String(node))
  } else if (node !== null && node !== undefined && typeof node !== 'boolean') {
    out.push(node)
  }
  return out
}

function sameNodes(a: ReactNode, b: ReactNode): boolean {
  const left = flat(a)
  const right = flat(b)
  return left.length === right.length && left.every((node, i) => sameNode(node, right[i]))
}

function sameNode(a: ReactNode, b: ReactNode): boolean {
  if (typeof a === 'string' || typeof b === 'string') return a === b
  if (!isValidElement(a) || !isValidElement(b) || a.type !== b.type) return false
  const left = a.props as Record<string, unknown>
  const right = b.props as Record<string, unknown>
  const keys = new Set([...Object.keys(left), ...Object.keys(right)])
  for (const key of keys) {
    const same =
      key === 'children' || key === 'label'
        ? sameNodes(left[key] as ReactNode, right[key] as ReactNode)
        : Object.is(left[key], right[key])
    if (!same) return false
  }
  return true
}

const sameInline = (a: string, b: string) => sameNodes(inline(a), inline(b))

const TASK = /^\[([ xX])\]([ \t]+(?=\S))/

function task(item: Block[]): Block[] {
  const [first, ...rest] = item
  if (first?.kind !== 'paragraph') return item
  return [
    {
      kind: 'paragraph',
      text: first.text.replace(TASK, (_, mark: string, space: string) => `[${mark.toLowerCase()}]${space}`),
    },
    ...rest,
  ]
}

function sameBlocks(a: Block[], b: Block[]): boolean {
  return a.length === b.length && a.every((block, i) => sameBlock(block, b[i]))
}

function sameBlock(a: Block, b: Block): boolean {
  switch (a.kind) {
    case 'heading':
      return b.kind === 'heading' && a.level === b.level && sameInline(a.text, b.text)
    case 'paragraph':
      return b.kind === 'paragraph' && sameInline(a.text, b.text)
    case 'code':
      return b.kind === 'code' && a.text === b.text && a.lang === b.lang
    case 'quote':
      return b.kind === 'quote' && sameBlocks(a.blocks, b.blocks)
    case 'rule':
      return b.kind === 'rule'
    case 'list':
      return (
        b.kind === 'list' &&
        a.ordered === b.ordered &&
        a.start === b.start &&
        a.items.length === b.items.length &&
        a.items.every((item, i) => sameBlocks(task(item), task(b.items[i])))
      )
    case 'table': {
      if (b.kind !== 'table' || a.head.length !== b.head.length || a.rows.length !== b.rows.length) return false
      const columns = a.head.map((_, j) => j)
      const sameRow = (x: string[], y: string[]) => columns.every((j) => sameInline(x[j] ?? '', y[j] ?? ''))
      return (
        columns.every((j) => a.align[j] === b.align[j]) &&
        sameRow(a.head, b.head) &&
        a.rows.every((row, i) => sameRow(row, b.rows[i]))
      )
    }
  }
}

export const sameMarkdown = (a: string, b: string) => sameBlocks(parseBlocks(a), parseBlocks(b))
