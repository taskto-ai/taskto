import { api } from '../api'
import type { ChatMemory } from '../api.gen'
import { type Key, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import './MemoryProposal.css'

const STATES: Record<string, Key> = {
  changed: 'conversations.memory.started.changed',
  deleted: 'conversations.memory.started.deleted',
  off: 'conversations.memory.started.off',
}

export function StartedNotesDialog({
  workspace,
  url,
  open,
  onClose,
}: {
  workspace: number
  url: string
  open: boolean
  onClose: () => void
}) {
  const t = useT()
  const loaded = useLoad(() => api<ChatMemory>(`${url}/memory`).then((r) => r.notes), [url])
  const notes = loaded.data?.map((note, position) => ({ ...note, key: `${url}#${position}` }))
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={t('conversations.memory.started.title')}
      description={t('conversations.memory.started.description')}
    >
      {loaded.error ? (
        <Notice tone="danger">{loaded.error}</Notice>
      ) : !notes ? (
        <Skeleton width="16rem" />
      ) : notes.length === 0 ? (
        <p>{t('conversations.memory.started.empty')}</p>
      ) : (
        <Rows label={t('conversations.memory.started.title')}>
          {notes.map((note) => (
            <Row
              key={note.key}
              title={<bdi className="ui-note-text">{note.text ?? t('conversations.memory.started.gone')}</bdi>}
              detail={STATES[note.state] && t(STATES[note.state])}
            />
          ))}
        </Rows>
      )}
      <p>
        <Link href={routePath({ workspace, section: 'settings', item: 'memory' })}>
          {t('conversations.memory.openSettings')}
        </Link>
      </p>
    </Dialog>
  )
}
