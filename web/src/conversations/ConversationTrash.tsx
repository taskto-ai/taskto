import { useRef, useState } from 'react'
import { ApiError, api, errorText, forAccount, ws } from '../api'
import type { ConversationTrash } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { steps } from '../session'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'

export type TrashAction = { workspace: number; user: number; target?: { id: number; name: string } }

type Props = {
  action: TrashAction
  close: () => void
  changed: (removed?: number) => void
}

export function TrashDialog({ action, close, changed }: Props) {
  const t = useT()
  const f = useFormat()
  const { target, workspace, user } = action
  const base = `${ws(workspace)}/conversations`
  const list = useLoad(
    () =>
      target ? Promise.resolve(undefined) : api<ConversationTrash>(`${base}/trash`, { headers: forAccount(user) }),
    [base, target, user],
  )
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState<number | null>(null)
  const pending = useRef(false)
  const mounted = useMounted()
  const submit = async (id: number) => {
    if (pending.current) return
    pending.current = true
    setBusy(id)
    setError(null)
    const s = steps(mounted)
    try {
      await api(`${base}/${id}/${target ? 'trash' : 'restore'}`, {
        method: 'POST',
        headers: forAccount(user),
        body: {},
      })
      if (!s.ok()) return
      close()
      changed(target?.id)
    } catch (e) {
      if (!s.ok()) return
      setError(e instanceof ApiError && e.code === 'conversation_busy' ? t('conversations.trashBlocked') : errorText(e))
      if (!target) list.reload()
    } finally {
      pending.current = false
      if (mounted.current) setBusy(null)
    }
  }
  return (
    <Dialog
      open
      onClose={close}
      dismissible={busy === null}
      title={t(target ? 'conversations.moveToTrash' : 'conversations.trash')}
      actions={
        target && (
          <>
            <Button variant="ghost" disabled={busy !== null} onClick={close}>
              {t('common.cancel')}
            </Button>
            <Button variant="danger" loading={busy !== null} onClick={() => submit(target.id)}>
              {t('conversations.moveToTrash')}
            </Button>
          </>
        )
      }
    >
      {error && <Notice tone="danger">{error}</Notice>}
      {target ? (
        <p>{t('conversations.trashConfirm', { name: target.name })}</p>
      ) : list.error ? (
        <Notice tone="danger">{list.error}</Notice>
      ) : list.loading ? (
        <p>{t('app.loading')}</p>
      ) : list.data?.conversations?.length ? (
        <Rows label={t('conversations.trash')}>
          {list.data.conversations.map((c) => {
            const name = c.title.trim() || t('conversations.untitledShort')
            return (
              <Row
                key={c.id}
                title={<bdi>{name}</bdi>}
                actions={
                  <Button
                    size="sm"
                    aria-label={t('conversations.restoreNamed', { name })}
                    disabled={busy !== null}
                    loading={busy === c.id}
                    onClick={() => submit(c.id)}
                  >
                    {t('conversations.restore')}
                  </Button>
                }
              >
                {t('conversations.trashDates', {
                  date: f.dateTime(c.trashed_at),
                  deadline: f.dateTime(c.restore_before),
                })}
              </Row>
            )
          })}
        </Rows>
      ) : (
        <p>{t('conversations.trashEmpty')}</p>
      )}
    </Dialog>
  )
}
