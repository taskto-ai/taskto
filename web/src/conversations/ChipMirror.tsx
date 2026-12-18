import type { ReactNode, Ref } from 'react'
import { Icon } from '../ui/Icon'
import { CHIP_GAP, type ChipKind, type ChipView } from './chips'

export const CHIP_ICONS = { document: 'file', card: 'boards' } as const satisfies Record<ChipKind, string>

export function ChipMirror({ view, mirror }: { view: ChipView; mirror: Ref<HTMLDivElement> }) {
  const nodes: ReactNode[] = []
  let at = 0
  for (const chip of view.chips) {
    if (chip.start > at) nodes.push(view.display.slice(at, chip.start))
    nodes.push(
      <span key={chip.start} className="ui-chat-link-chip" data-kind={chip.kind}>
        {CHIP_GAP}
        {chip.label}
        <Icon name={CHIP_ICONS[chip.kind]} size={16} className="ui-chat-link-chip-icon" />
      </span>,
    )
    at = chip.end
  }
  nodes.push(view.display.slice(at), '\u200b')
  return (
    <div ref={mirror} className="ui-chat-input-mirror" aria-hidden="true">
      {nodes}
    </div>
  )
}
