import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import { ApiError, type ComputerNode, computerTerminalsPath, errorText, forAccount, type OpenedTerminal } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { useComputersHere } from '../settings/hereComputer'
import { useReauth } from '../settings/useReauth'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { aboutTerminal, blockedBy, type ComputerShell, HOME, readFolders, readTerminals } from './computerTerminals'
import { deskApi, failure } from './deskApi'
import { TerminalBlocked } from './TerminalBlocked'

export function ComputerTerminalDialog({
  computers,
  first,
  workspace,
  user,
  onClose,
  onOpened,
  onChanged,
}: {
  computers: ComputerNode[]
  first: ComputerNode
  workspace: number
  user: number
  onClose: () => void
  onOpened: (shell: ComputerShell) => void
  onChanged: () => void
}) {
  const t = useT()
  const form = useId()
  const mounted = useMounted()
  const reauth = useReauth()
  const inflight = useRef(false)
  const [chosen, setChosen] = useState(first)
  const [wanted, setWanted] = useState(HOME)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const offers = computers.find((c) => c.id === chosen.id)
  const node = offers ?? chosen
  const left = offers === undefined
  const listed = useComputersHere(left ? [node, ...computers] : computers)
  const state = useLoad(() => readTerminals(node.id, user), [node.id, user])
  const folders = useLoad(() => readFolders(node.id, user), [node.id, user])
  const offered = folders.data?.filter((f) => f.state !== 'missing') ?? []
  const picked = offered.find((f) => f.id === wanted)
  const folder = picked?.id ?? HOME
  const why = state.data ? blockedBy(state.data) : null
  const needed = state.data?.password_needed === true
  const ready = !left && state.data !== undefined && why === null && (!needed || reauth.ready)
  const again = () => {
    state.reload()
    folders.reload()
  }

  const formRef = useRef<HTMLFormElement>(null)
  const folderRef = useRef<HTMLSelectElement>(null)
  const wasBlocked = useRef(false)
  useEffect(() => {
    if (why) wasBlocked.current = true
    else if (state.data && wasBlocked.current) {
      wasBlocked.current = false
      if (!formRef.current?.contains(document.activeElement)) folderRef.current?.focus()
    }
  }, [why, state.data])

  const open = async (e: FormEvent) => {
    e.preventDefault()
    if (inflight.current || !ready) return
    inflight.current = true
    setBusy(true)
    setError(null)
    const { password, code } = reauth.take()
    const proof = needed ? { password, ...(code ? { code } : {}) } : {}
    try {
      const { id } = await deskApi<OpenedTerminal>(computerTerminalsPath(node.id), {
        method: 'POST',
        headers: forAccount(user),
        body: { kind: 'shell', folder, cols: 80, rows: 24, ...proof },
      })
      if (mounted.current) onOpened({ node, id, folder, label: picked?.label })
      else onChanged()
    } catch (e) {
      if (!mounted.current) return
      const unable = e instanceof ApiError && e.code === 'reauth_unavailable'
      setError(unable ? t('desk.computerTerminal.noPassword') : failure(e, true, errorText))
      again()
    } finally {
      inflight.current = false
      if (mounted.current) setBusy(false)
    }
  }

  return (
    <Dialog
      open
      onClose={busy ? () => {} : onClose}
      title={t('desk.computerTerminal.title')}
      actions={
        <>
          <Button onClick={onClose} disabled={busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={form} variant="primary" loading={busy} disabled={!ready}>
            {t('desk.computerTerminal.start')}
          </Button>
        </>
      }
    >
      <form id={form} ref={formRef} className="desk-terminal-form" onSubmit={(e) => void open(e)}>
        <Field label={t('desk.computerTerminal.computer')}>
          <Select
            value={node.id}
            disabled={busy}
            onChange={(e) => {
              reauth.clear()
              setError(null)
              setWanted(HOME)
              setChosen(computers.find((c) => c.id === Number(e.target.value)) ?? node)
            }}
          >
            {listed.computers.map((c) => (
              <option key={c.id} value={c.id}>
                {listed.nameOf(c)}
              </option>
            ))}
          </Select>
        </Field>
        {left && <Notice tone="warning">{t('desk.computerTerminal.left', { computer: node.name })}</Notice>}
        {!left && !state.data && !state.error && (
          <p role="status">{t('desk.computerTerminal.asking', { computer: node.name })}</p>
        )}
        {!left && state.error && <Notice tone="danger">{state.error}</Notice>}
        {!left && why && (
          <TerminalBlocked
            why={why}
            node={node}
            settings={{ workspace, onOpen: onClose }}
            busy={state.loading === true}
            onAgain={again}
          />
        )}
        {!left && state.data && !why && (
          <>
            <Field label={t('desk.computerTerminal.folder')} hint={t('desk.computerTerminal.noWall')}>
              <Select ref={folderRef} value={folder} disabled={busy} onChange={(e) => setWanted(e.target.value)}>
                <option value={HOME}>{t('desk.computerTerminal.home')}</option>
                {offered.map((f) => (
                  <option key={f.id} value={f.id}>
                    {f.label}
                  </option>
                ))}
              </Select>
            </Field>
            {folders.error && (
              <Notice
                tone="warning"
                action={
                  <Button size="sm" loading={folders.loading === true} onClick={folders.reload}>
                    {t('desk.computerTerminal.checkAgain')}
                  </Button>
                }
              >
                {t('desk.computerTerminal.foldersFailed', { computer: node.name })}
              </Notice>
            )}
            <Notice tone="warning">{aboutTerminal(t, node.name, folder, picked?.label)}</Notice>
            <p>{t('desk.computerTerminal.kept')}</p>
            {needed && (
              <>
                <p>{t('desk.computerTerminal.password')}</p>
                {reauth.fields}
              </>
            )}
          </>
        )}
        {error && <Notice tone="danger">{error}</Notice>}
      </form>
    </Dialog>
  )
}
