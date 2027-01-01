import type { Key } from '../i18n'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Prop } from './CardMeta'
import type { Part } from './cardParts'

const WORDS: Record<Part, { label: Key; text: Key }> = {
  labels: { label: 'boards.newLabel', text: 'boards.label' },
  blocked: { label: 'boards.setBlocked', text: 'boards.blocked' },
  docs: { label: 'boards.linkDocument', text: 'boards.document' },
  conversations: { label: 'boards.linkConversation', text: 'boards.conversation' },
}

export function AddParts({ parts, busy, onAdd }: { parts: Part[]; busy: boolean; onAdd: (part: Part) => void }) {
  const t = useT()
  if (parts.length === 0) return null
  return (
    <Prop label={t('boards.add')} hideLabel>
      <div className="ui-board-add-parts">
        {parts.map((part) => (
          <Button
            key={part}
            size="sm"
            variant="ghost"
            edge="start"
            icon="plus"
            data-focus-group={part}
            aria-label={t(WORDS[part].label)}
            disabled={busy && part === 'blocked'}
            onClick={() => onAdd(part)}
          >
            {t(WORDS[part].text)}
          </Button>
        ))}
      </div>
    </Prop>
  )
}
