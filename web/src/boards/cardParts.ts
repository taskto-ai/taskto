import { useState } from 'react'
import type { Card } from '../api'

export const PARTS = ['labels', 'blocked', 'docs', 'conversations'] as const

export type Part = (typeof PARTS)[number]

export function hasPart(card: Card, part: Part): boolean {
  return part === 'blocked' ? card.blocked : card[part].length > 0
}

export function mayEditPart(card: Card, part: Part, canWrite: boolean): boolean {
  return canWrite && (card.column !== 'archived' || part === 'docs' || part === 'conversations')
}

export function useOpenParts(version: number | undefined) {
  const [openedAt, setOpenedAt] = useState<Partial<Record<Part, number>>>({})
  const isOpen = (part: Part) =>
    part === 'blocked' ? openedAt.blocked !== undefined && openedAt.blocked === version : openedAt[part] !== undefined
  const setOpen = (part: Part, open: boolean) =>
    setOpenedAt((parts) => ({ ...parts, [part]: open ? version : undefined }))
  return { isOpen, setOpen }
}
