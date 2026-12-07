import { useT } from '../i18n'
import { MENTION_KINDS, type MentionItem } from './mentionSearch'

export function optionId(id: string, n: number): string {
  return `${id}-option-${n}`
}

export function MentionMenu({
  id,
  items,
  current,
  onChoose,
}: {
  id: string
  items: MentionItem[]
  current: number
  onChoose: (item: MentionItem) => void
}) {
  const t = useT()
  return (
    <div className="ui-chat-mention-menu" id={`${id}-menu`} role="listbox" aria-label={t('conversations.mentionMenu')}>
      {MENTION_KINDS.map((kind) => {
        const group = items.map((item, n) => ({ item, n })).filter(({ item }) => item.kind === kind)
        if (group.length === 0) return null
        return (
          <div key={kind} className="ui-chat-mention-group">
            <div className="ui-chat-mention-heading" role="presentation">
              {t(`conversations.mentionGroup.${kind}`)}
            </div>
            {group.map(({ item, n }) => (
              <div
                key={item.key}
                id={optionId(id, n)}
                role="option"
                tabIndex={-1}
                aria-selected={n === current}
                className="ui-chat-mention-option"
                data-active={n === current || undefined}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => onChoose(item)}
                onKeyDown={(e) => {
                  if (e.key !== 'Enter' && e.key !== ' ') return
                  e.preventDefault()
                  onChoose(item)
                }}
              >
                <span className="ui-chat-mention-label">{item.label}</span>
                {item.detail && <span className="ui-chat-mention-detail">{item.detail}</span>}
              </div>
            ))}
          </div>
        )
      })}
    </div>
  )
}
