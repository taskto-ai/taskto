import { type KeyboardEvent, useRef, useState } from 'react'
import type { Doc } from '../api'
import { useT } from '../i18n'
import { docLabel, docName, useDocs } from '../knowledge/docs'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { useDraft } from './drafts'

export const PICKER_LIMIT = 50

export function matchDocs(docs: Doc[], linked: string[], query: string): string[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  return docs
    .map((d) => d.path)
    .filter((p) => !linked.includes(p))
    .filter((p) => {
      const lower = p.toLowerCase()
      return words.every((w) => lower.includes(w))
    })
    .sort((a, b) => a.localeCompare(b))
}

const split = (path: string) => {
  const at = path.lastIndexOf('/')
  return { name: docName(path), folder: at < 0 ? '' : path.slice(0, at) }
}

export function DocumentPicker({
  base,
  linked,
  busy,
  onOpen,
  onPick,
}: {
  base: string
  linked: string[]
  busy: boolean
  onOpen: () => void
  onPick: (path: string) => Promise<boolean>
}) {
  const t = useT()
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const trigger = useRef<HTMLButtonElement>(null)
  const round = useRef(0)
  const docs = useDocs(open ? base : null)
  useDraft(open && query.trim() !== '')

  const close = () => {
    round.current++
    setOpen(false)
    setQuery('')
    trigger.current?.focus()
  }
  const pick = async (path: string) => {
    const at = round.current
    if ((await onPick(path)) && round.current === at) close()
  }
  const key = (e: KeyboardEvent) => {
    if (e.key !== 'Escape') return
    e.preventDefault()
    close()
  }

  const found = docs.data ? matchDocs(docs.data, linked, query) : []
  const shown = found.slice(0, PICKER_LIMIT)
  const opener = (
    <div>
      <Button
        ref={trigger}
        size="sm"
        aria-expanded={open}
        onClick={() => {
          if (open) return close()
          setOpen(true)
          onOpen()
        }}
      >
        {t('boards.linkDocumentOpen')}
      </Button>
    </div>
  )
  return (
    <div className="ui-board-picker-block">
      {opener}
      {open && (
        <fieldset className="ui-board-picker" onKeyDown={key}>
          <legend className="ui-visually-hidden">{t('boards.linkDocument')}</legend>
          <Field label={t('boards.findDocument')}>
            <Input
              size="sm"
              type="search"
              autoComplete="off"
              autoFocus
              placeholder={t('boards.findDocumentPlaceholder')}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </Field>
          {docs.error && (
            <Notice
              tone="danger"
              action={
                <Button size="sm" onClick={docs.reload}>
                  {t('app.tryAgain')}
                </Button>
              }
            >
              {docs.error}
            </Notice>
          )}
          {!docs.data && !docs.error && <Skeleton width="60%" />}
          {docs.data && (
            <p className="ui-board-muted" aria-live="polite">
              {found.length === 0
                ? t(docs.data.length === 0 ? 'boards.noDocumentsInSpace' : 'boards.noDocumentMatches')
                : t('boards.documentMatches', { count: found.length })}
            </p>
          )}
          {shown.length > 0 && (
            <ul className="ui-board-pick-list">
              {shown.map((path) => {
                const { name, folder } = split(path)
                return (
                  <li key={path}>
                    <Button
                      variant="ghost"
                      size="sm"
                      className="ui-board-pick"
                      disabled={busy}
                      aria-label={t('boards.linkNamed', { name: docLabel(path) })}
                      onClick={() => pick(path)}
                    >
                      <span className="ui-board-pick-name">{name}</span>
                      {folder && <span className="ui-board-pick-folder">{folder}</span>}
                    </Button>
                  </li>
                )
              })}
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
