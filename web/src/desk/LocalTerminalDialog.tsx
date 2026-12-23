import { type FormEvent, useId, useRef, useState } from 'react'
import { errorText, LOCAL_TERMINALS } from '../api'
import type { LocalTerminalList, LocalTerminalOpened } from '../api.gen'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { useReauth } from '../settings/useReauth'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { deskApi, failure } from './deskApi'

const HOME = 'home'

export function LocalTerminalDialog({
  list,
  onClose,
  onOpened,
  onChanged,
}: {
  list: LocalTerminalList
  onClose: () => void
  onOpened: (id: string, path: string) => void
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
        body: { folder, cols: 80, rows: 24, ...proof },
      })
      if (mounted.current) onOpened(id, list.folders?.find((f) => f.id === folder)?.path ?? '')
      else onChanged()
    } catch (e) {
      if (!mounted.current) return
      setError(failure(e, true, errorText))
      onChanged()
    } finally {
      inflight.current = false
      if (mounted.current) setBusy(false)
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title={t('desk.localTerminal.title')}
      actions={
        <>
          <Button variant="ghost" onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button
            type="submit"
            form={form}
            variant="primary"
            loading={busy}
            disabled={list.password_needed && !reauth.ready}
          >
            {t('desk.localTerminal.start')}
          </Button>
        </>
      }
    >
      <form id={form} className="desk-terminal-form" onSubmit={(e) => void open(e)}>
        <Field label={t('desk.localTerminal.folder')}>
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
