import { type FormEvent, useEffect, useRef, useState } from 'react'
import { ApiError, api, type ConversationMembers, errorText, type Member, ws } from '../api'
import type { ConversationShareAvailability } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Avatar } from '../ui/Avatar'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Disclosure } from '../ui/Disclosure'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { PrivateReadsNotice } from './PrivateReadsNotice'
import { PublicChatLink } from './PublicChatLink'
import './Conversations.css'

export function ShareDialog({
  workspace,
  url,
  owner,
  open,
  onClose,
  suggested = [],
  onShared,
  onChanged,
  onAttachments,
}: {
  workspace: number
  url: string
  owner: number
  open: boolean
  onClose: () => void
  suggested?: number[]
  onShared?: (done: number[]) => void
  onChanged?: () => void
  onAttachments?: () => void
}) {
  const t = useT()
  const format = useFormat()
  const shared = useLoad(() => api<ConversationMembers>(`${url}/members`).then((r) => r.members ?? []), [url])
  const availability = useLoad(() => api<ConversationShareAvailability>(`${url}/share-availability`), [url])
  const everyone = useLoad(
    () => api<{ members: Member[] }>(`${ws(workspace)}/members`).then((r) => r.members),
    [workspace],
  )
  const live = useRef(open)
  useEffect(() => {
    live.current = open
    return () => {
      live.current = false
    }
  }, [open])
  const [role, setRole] = useState('viewer')
  const [chosen, setChosen] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const change = async (run: () => Promise<unknown>) => {
    setBusy(true)
    setError(null)
    try {
      await run()
      shared.reload()
      availability.reload()
      onChanged?.()
      return true
    } catch (e) {
      setError(errorText(e))
      if (e instanceof ApiError && e.code === 'conversation_private_reads_unseen') availability.reload()
      return false
    } finally {
      setBusy(false)
    }
  }
  const give = (user: number, access: { role: string; if_new?: true }) =>
    api(`${url}/members/${user}`, {
      method: 'PUT',
      body: { ...access, private_reads: availability.data?.private_reads },
    })
  const add = async (e: FormEvent) => {
    e.preventDefault()
    e.stopPropagation()
    if (!chosen) return
    const person = Number(chosen)
    if (await change(() => give(person, { role }))) {
      setRole('viewer')
      setChosen('')
      onShared?.([person])
    }
  }
  const remove = (user: number) => change(() => api(`${url}/members/${user}`, { method: 'DELETE' }))

  const people = shared.data ?? []
  const candidates = (everyone.data ?? []).filter(
    (m) => m.id !== owner && !m.disabled && !people.some((p) => p.user.id === m.id),
  )
  const mentioned = candidates.filter((m) => suggested.includes(m.id))
  const noOthers = everyone.data !== undefined && candidates.length === 0
  const emptyLine =
    shared.data === undefined
      ? null
      : people.length === 0
        ? t(noOthers ? 'conversations.share.nobody' : 'conversations.share.none')
        : noOthers
          ? t('conversations.share.noOthers')
          : null
  const loadError = shared.error ?? everyone.error ?? availability.error
  const privateAttachments = availability.data?.private_attachments === true
  useEffect(() => {
    if (privateAttachments) onAttachments?.()
  }, [privateAttachments, onAttachments])
  const blocked = availability.data?.private_attachments !== false || !!availability.error || shared.data === undefined
  const addMentioned = async () => {
    const same = sameLogin()
    const done: number[] = []
    const ok = await change(async () => {
      for (const m of mentioned) {
        if (!live.current || !same()) break
        try {
          await give(m.id, { role: 'viewer', if_new: true })
        } catch (e) {
          if (!(e instanceof ApiError && e.code === 'conversation_member_exists')) throw e
        }
        done.push(m.id)
      }
    })
    if (done.length > 0) {
      if (!ok) shared.reload()
      onShared?.(done)
    }
  }

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={t('conversations.share.title')}
      actions={
        <Button variant="primary" onClick={onClose}>
          {t('conversations.share.done')}
        </Button>
      }
    >
      <div className="ui-chat-share">
        {(error ?? loadError) && (
          <Notice
            tone="danger"
            action={availability.error && <Button onClick={availability.reload}>{t('app.tryAgain')}</Button>}
          >
            {error ?? loadError}
          </Notice>
        )}
        {availability.data?.private_attachments && (
          <Notice tone="warning">{t('conversations.share.attachmentsBlocked')}</Notice>
        )}
        {availability.data?.private_attachments === false && <PrivateReadsNotice reads={availability.data} />}
        {mentioned.length > 0 && (
          <div className="ui-chat-share-mentioned">
            <p className="ui-chat-share-note">
              {t('conversations.share.mentioned', { names: format.list(mentioned.map((m) => m.name)) })}
            </p>
            <Button loading={busy} disabled={busy || blocked} onClick={addMentioned}>
              {t('conversations.share.mentionedAdd')}
            </Button>
          </div>
        )}
        <form className="ui-chat-share-add" onSubmit={add}>
          <Field label={t('conversations.share.person')}>
            <Select
              value={chosen}
              onChange={(e) => setChosen(e.target.value)}
              disabled={busy || blocked || candidates.length === 0}
            >
              <option value="">{t('conversations.share.choose')}</option>
              {candidates.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.name}
                </option>
              ))}
            </Select>
          </Field>
          <Field label={t('conversations.share.access')}>
            <Select
              value={role}
              onChange={(event) => setRole(event.target.value)}
              disabled={busy || blocked || candidates.length === 0}
            >
              <option value="viewer">{t('conversations.share.viewer')}</option>
              <option value="participant">{t('conversations.share.participant')}</option>
            </Select>
          </Field>
          <Button type="submit" variant="primary" loading={busy} disabled={busy || blocked || !chosen}>
            {t('conversations.share.add')}
          </Button>
        </form>
        {emptyLine && <p className="ui-chat-share-note">{emptyLine}</p>}
        {people.length > 0 && (
          <Rows label={t('conversations.share.people')}>
            {people.map((p) => (
              <Row
                key={p.user.id}
                leading={<Avatar name={p.user.name} size="sm" decorative />}
                title={p.user.name}
                status={
                  <Select
                    size="sm"
                    aria-label={t('conversations.share.accessFor', { name: p.user.name })}
                    value={p.role}
                    disabled={busy || blocked}
                    onChange={(event) => {
                      const role = event.target.value
                      change(() => give(p.user.id, { role }))
                    }}
                  >
                    <option value="viewer">{t('conversations.share.viewer')}</option>
                    <option value="participant">{t('conversations.share.participant')}</option>
                  </Select>
                }
                actions={
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={busy}
                    aria-label={t('conversations.share.remove', { name: p.user.name })}
                    onClick={() => remove(p.user.id)}
                  >
                    {t('conversations.share.removeLabel')}
                  </Button>
                }
              />
            ))}
          </Rows>
        )}
        <dl className="ui-chat-share-means">
          <dt>{t('conversations.share.viewer')}</dt>
          <dd>{t('conversations.share.viewerMeans')}</dd>
          <dt>{t('conversations.share.participant')}</dt>
          <dd>{t('conversations.share.participantMeans')}</dd>
        </dl>
        <p className="ui-chat-share-note">{t('conversations.share.turnsOff')}</p>
        <Disclosure look="text" summary={t('conversations.share.seesTitle')}>
          <ul className="ui-chat-share-sees-list">
            <li>{t('conversations.share.sees.read')}</li>
            <li>{t('conversations.share.sees.filtered')}</li>
            <li>{t('conversations.share.sees.readOnly')}</li>
            <li>{t('conversations.share.sees.attachments')}</li>
          </ul>
        </Disclosure>
        {everyone.data?.some((m) => m.id === owner && m.role === 'admin') && (
          <PublicChatLink
            key={url}
            url={`${url}/publication`}
            attached={availability.data?.private_attachments !== false}
            privateReads={availability.loading || availability.error ? undefined : availability.data}
            onReview={availability.reload}
          />
        )}
      </div>
    </Dialog>
  )
}
