import { isValidElement, type ReactNode } from 'react'
import { type Block, inline, Mention, parseBlocks, taskItem } from './markdown'

function nodeText(node: ReactNode): string {
  if (Array.isArray(node)) return node.map(nodeText).join('')
  if (typeof node === 'string' || typeof node === 'number') return String(node)
  if (!isValidElement<{ children?: ReactNode; label?: ReactNode; alt?: string }>(node)) return ''
  if (node.type === 'br') return ' '
  const { children, label, alt } = node.props
  if (node.type === Mention) return `@${nodeText(label)}`
  return nodeText(children ?? label ?? alt)
}

const inlineText = (text: string) => nodeText(inline(text))

function itemText(item: Block[]): string {
  const task = taskItem(item)
  return task ? `${inlineText(task.text)} ${blocksText(task.rest)}` : blocksText(item)
}

function blockText(block: Block): string {
  switch (block.kind) {
    case 'heading':
    case 'paragraph':
      return inlineText(block.text)
    case 'code':
      return block.text
    case 'quote':
      return blocksText(block.blocks)
    case 'list':
      return block.items.map(itemText).join(' ')
    case 'table':
      return [block.head, ...block.rows.map((row) => row.slice(0, block.head.length))].flat().map(inlineText).join(' ')
    case 'rule':
      return ''
  }
}

const blocksText = (blocks: Block[]): string => blocks.map(blockText).join(' ')

export const markdownText = (text: string) => blocksText(parseBlocks(text)).replace(/\s+/g, ' ').trim()
