import { useState } from 'react'
import { useT } from '../i18n'
import { useAgentPrivate } from '../knowledge/agentPrivate'
import { useDocs } from '../knowledge/docs'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Icon } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import { personalLabel } from './personalPaths'

export function PickPersonalFile({
  base,
  selected,
  onClose,
  onPick,
}: {
  base: string
  selected: string[]
  onClose: () => void
  onPick: (path: string, version: string) => void
}) {
  const t = useT()
  const [query, setQuery] = useState('')
  const [limit, setLimit] = useState(40)
  const docs = useDocs(base, 'personal')
  const marks = useAgentPrivate(base, docs.data)
  const matches = marks.loading
    ? undefined
    : docs.data?.filter(
        (doc) =>
          !selected.includes(doc.path) &&
          !marks.state(doc.path) &&
          personalLabel(doc.path).toLowerCase().includes(query.trim().toLowerCase()),
      )
  return (
    <Dialog open title={t('conversations.attach.fromFiles')} onClose={onClose}>
      <div className="kb-form">
        <Field label={t('conversations.attach.searchFiles')}>
          <Input data-autofocus value={query} onChange={(e) => setQuery(e.target.value)} />
        </Field>
        {(docs.error || marks.error) && <Notice tone="danger">{docs.error ?? marks.error}</Notice>}
        {!matches && !docs.error && !marks.error && <Skeleton shape="block" height="100px" />}
        {matches?.length === 0 && <EmptyState title={t('conversations.attach.noFiles')} />}
        {!!matches?.length && !marks.error && (
          <Rows label={t('files.mine.title')}>
            {matches.slice(0, limit).map((doc) => (
              <Row
                key={doc.path}
                title={personalLabel(doc.path)}
                leading={<Icon name="file" />}
                onOpen={() => onPick(doc.path, doc.version)}
              />
            ))}
          </Rows>
        )}
        {!!matches && matches.length > limit && <Button onClick={() => setLimit(limit + 40)}>{t('files.more')}</Button>}
      </div>
    </Dialog>
  )
}
