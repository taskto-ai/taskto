import { type KeyboardEvent, type ReactNode, useRef, useState } from 'react'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { useDraft } from './drafts'

export const PICKER_LIMIT = 50

export interface LinkOption {
  id: string
  name: string
  hint?: string
  label: string
}

export interface LinkPickerWords {
  opener: string
  legend: string
  find: string
  placeholder: string
  empty: string
  noMatch: string
  matches: (count: number) => string
}

export const matchesWords = (text: string, query: string) => {
  const lower = text.toLowerCase()
  return query
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .every((word) => lower.includes(word))
}

export function LinkPicker({
  words,
  open,
  onOpen,
  linked,
  busy,
  loaded,
  isEmpty,
  error,
  onRetry,
  search,
  onPick,
}: {
  words: LinkPickerWords
  open: boolean
  onOpen: (open: boolean) => void
  linked: boolean
  busy: boolean
  loaded: boolean
  isEmpty: boolean
  error: string | null
  onRetry: () => void
  search: (query: string) => LinkOption[]
  onPick: (id: string) => Promise<boolean>
}) {
  const t = useT()
  const [query, setQuery] = useState('')
  const trigger = useRef<HTMLButtonElement>(null)
  const round = useRef(0)
  useDraft(open && query.trim() !== '')

  const close = () => {
    round.current++
    onOpen(false)
    setQuery('')
    trigger.current?.focus()
  }
  const pick = async (id: string) => {
    const at = round.current
    if ((await onPick(id)) && round.current === at) close()
  }
  const key = (e: KeyboardEvent) => {
    if (e.key !== 'Escape') return
    e.preventDefault()
    close()
  }

  const found = loaded ? search(query) : []
  const shown = found.slice(0, PICKER_LIMIT)
  let status: ReactNode = null
  if (loaded) status = found.length > 0 ? words.matches(found.length) : isEmpty ? words.empty : words.noMatch
  return (
    <div className="ui-board-picker-block">
      {linked && (
        <div>
          <Button
            ref={trigger}
            size="sm"
            variant="ghost"
            icon="plus"
            className="ui-board-picker-opener"
            aria-expanded={open}
            data-focus-default
            onClick={() => (open ? close() : onOpen(true))}
          >
            {words.opener}
          </Button>
        </div>
      )}
      {open && (
        <fieldset className="ui-board-picker" onKeyDown={key}>
          <legend className="ui-visually-hidden">{words.legend}</legend>
          <Field label={words.find}>
            <Input
              size="sm"
              type="search"
              autoComplete="off"
              autoFocus
              placeholder={words.placeholder}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </Field>
          {error && (
            <Notice
              tone="danger"
              action={
                <Button size="sm" onClick={onRetry}>
                  {t('app.tryAgain')}
                </Button>
              }
            >
              {error}
            </Notice>
          )}
          {!loaded && !error && <Skeleton width="60%" />}
          {status && (
            <p className="ui-board-muted" aria-live="polite">
              {status}
            </p>
          )}
          {shown.length > 0 && (
            <ul className="ui-board-pick-list">
              {shown.map(({ id, name, hint, label }) => (
                <li key={id}>
                  <Button
                    variant="ghost"
                    size="sm"
                    className="ui-board-pick"
                    disabled={busy}
                    aria-label={label}
                    onClick={() => pick(id)}
                  >
                    <span className="ui-board-pick-name">{name}</span>
                    {hint && <span className="ui-board-pick-hint">{hint}</span>}
                  </Button>
                </li>
              ))}
            </ul>
          )}
          {found.length > shown.length && (
            <p className="ui-board-muted">{t('boards.documentMatchesMore', { count: PICKER_LIMIT })}</p>
          )}
          <div>
            <Button size="sm" variant="ghost" onClick={close}>
              {t('common.cancel')}
            </Button>
          </div>
        </fieldset>
      )}
    </div>
  )
}
