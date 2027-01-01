import { type KeyboardEvent, useRef, useState } from 'react'
import { useT } from '../i18n'
import type { IconName } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { moreFrom, useOverflows } from '../ui/useOverflows'
import '../ui/ScrollCue.css'
import './EditorToolbar.css'

export interface EditorTool {
  name: string
  icon: IconName
  label: string
  run: () => void
  pressed?: boolean
  busy?: boolean
}

export function EditorToolbar({ groups }: { groups: readonly (readonly EditorTool[])[] }) {
  const t = useT()
  const [row, setRow] = useState<HTMLDivElement | null>(null)
  const more = moreFrom(useOverflows(row))
  const buttons = useRef(new Map<string, HTMLButtonElement>())
  const names = groups.flat().map((tool) => tool.name)
  const [stop, setStop] = useState(names[0])

  const move = (e: KeyboardEvent<HTMLDivElement>) => {
    const from = names.findIndex((name) => buttons.current.get(name) === e.target)
    if (from < 0) return
    const ahead = getComputedStyle(e.currentTarget).direction === 'rtl' ? 'ArrowLeft' : 'ArrowRight'
    const last = names.length - 1
    const to =
      e.key === 'Home'
        ? 0
        : e.key === 'End'
          ? last
          : e.key === 'ArrowLeft' || e.key === 'ArrowRight'
            ? (from + (e.key === ahead ? 1 : last) + names.length) % names.length
            : -1
    if (to < 0) return
    e.preventDefault()
    buttons.current.get(names[to])?.focus()
  }

  return (
    <div className="kb-toolbar">
      <div
        ref={setRow}
        className="kb-toolbar-row ui-scroll-cue"
        data-more={more}
        role="toolbar"
        aria-label={t('knowledge.editor.toolbar')}
        onKeyDown={move}
      >
        {groups.map((group) => (
          <span key={group[0].name} className="kb-toolbar-group">
            {group.map((tool) => (
              <IconButton
                key={tool.name}
                ref={(el) => {
                  if (el) buttons.current.set(tool.name, el)
                  else buttons.current.delete(tool.name)
                }}
                className="kb-toolbar-tool"
                icon={tool.icon}
                label={tool.label}
                aria-pressed={tool.pressed}
                aria-busy={tool.busy || undefined}
                aria-disabled={tool.busy || undefined}
                tabIndex={stop === tool.name ? 0 : -1}
                onFocus={() => setStop(tool.name)}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => {
                  if (!tool.busy) tool.run()
                }}
              />
            ))}
          </span>
        ))}
      </div>
    </div>
  )
}
