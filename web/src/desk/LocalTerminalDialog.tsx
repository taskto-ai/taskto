import { type FormEvent, useId, useRef, useState } from 'react'
import { ApiError, errorText, forAccount, LOCAL_TERMINALS } from '../api'
import type { LocalTerminalList, LocalTerminalOpened } from '../api.gen'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { useReauth } from '../settings/useReauth'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { HOME } from './computerTerminals'
import { deskApi, failure } from './deskApi'
import { type LocalShell, pathOf } from './localTerminals'

export function LocalTerminalDialog({
  list,
  user,
  onClose,
  onOpened,
  onChanged,
}: {
  list: LocalTerminalList
  user: number
  onClose: () => void
  onOpened: (shell: LocalShell) => void
  onChanged: () => void
}) {
  const t = useT()
  const form = useId()
  const mounted = useMounted()
  const reauth = useReauth()
  const inflight = useRef(false)
  const [folder, setFolder] = useState(HOME)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const open = async (e: FormEvent) => {
    e.preventDefault()
    if (inflight.current || (list.password_needed && !reauth.ready)) return
    inflight.current = true
    setBusy(true)
    setError(null)
    const { password, code } = reauth.take()
    const proof = list.password_needed ? { password, ...(code ? { code } : {}) } : {}
    try {
      const { id } = await deskApi<LocalTerminalOpened>(LOCAL_TERMINALS, {
        method: 'POST',
        headers: forAccount(user),
        body: { folder, cols: 80, rows: 24, ...proof },
      })
      if (mounted.current) onOpened({ id, path: pathOf(list, folder) })
      else onChanged()
    } catch (e) {
      if (!mounted.current) return
      const unable = e instanceof ApiError && e.code === 'reauth_unavailable'
      setError(unable ? t('desk.computerTerminal.noPassword') : failure(e, true, errorText))
      onChanged()
    } finally {
      inflight.current = false
      if (mounted.current) setBusy(false)
    }
  }

  return (
    <Dialog
      open
      onClose={busy ? () => {} : onClose}
      title={t('desk.localTerminal.title')}
      actions={
        <>
          <Button onClick={onClose} disabled={busy}>
            {t('common.cancel')}
          </Button>
          <Button
            type="submit"
            form={form}
            variant="primary"
            loading={busy}
            disabled={list.password_needed && !reauth.ready}
          >
            {t('desk.computerTerminal.start')}
          </Button>
        </>
      }
    >
      <form id={form} className="desk-terminal-form" onSubmit={(e) => void open(e)}>
        <Field label={t('desk.computerTerminal.folder')}>
          <Select value={folder} disabled={busy} onChange={(e) => setFolder(e.target.value)}>
            {list.folders?.map((f) => (
              <option key={f.id} value={f.id}>
                {f.id === HOME ? t('desk.localTerminal.home', { path: f.path }) : f.path}
              </option>
            ))}
          </Select>
        </Field>
        <Notice tone="warning">{t('desk.localTerminal.reach')}</Notice>
        <p>{t('desk.localTerminal.kept')}</p>
        {list.password_needed && (
          <>
            <p>{t('desk.localTerminal.password')}</p>
            {reauth.fields}
          </>
        )}
        {error && <Notice tone="danger">{error}</Notice>}
      </form>
    </Dialog>
  )
}
