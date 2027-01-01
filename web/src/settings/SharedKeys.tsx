import { useEffect, useRef, useState } from 'react'
import { api, forAccount, type Member, type VaultSharedEntry, type VaultSharedList, ws } from '../api'
import { likelyCredential } from '../conversations/credentialDetector'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { onSessionChange, sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { useConfirm } from '../ui/ConfirmDialog'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { Alert, Empty, Loading, Section, useAction } from './parts'

export function SharedKeys({ workspace, user }: { workspace: number; user: number }) {
  const t = useT()
  const path = `${ws(workspace)}/shared-keys`
  const list = useLoad(async () => {
    const headers = forAccount(user)
    const [{ keys }, { members }] = await Promise.all([
      api<VaultSharedList>(path, { headers }),
      api<{ members: Member[] }>(`${ws(workspace)}/members`, { headers }),
    ])
    return { keys, members }
  }, [workspace, user])
  const [edit, setEdit] = useState<VaultSharedEntry | 'new'>()
  const [dialog, confirm] = useConfirm()
  const action = useAction()
  const toggleAnswers = async (entry: VaultSharedEntry) => {
    const same = sameLogin()
    const enabled = !entry.answers
    if (
      enabled &&
      !(await confirm({
        title: t('settings.keys.allowAnswers', { name: entry.name }),
        body: t('settings.keys.answerWarning'),
        tone: 'danger',
        confirmLabel: t('settings.keys.acceptAnswers'),
      }))
    )
      return
    if (!same()) return
    if (
      await action.run(() =>
        api(`${path}/${entry.id}/answers`, {
          method: 'PUT',
          headers: forAccount(user),
          body: { version: entry.version, enabled, accept_risk: enabled },
        }),
      )
    )
      list.reload()
  }
  const remove = async (entry: VaultSharedEntry) => {
    const same = sameLogin()
    if (
      !(await confirm({
        title: t('settings.keys.confirm', { name: entry.name }),
        body: t('settings.keys.warning'),
        tone: 'danger',
        confirmLabel: t('settings.keys.remove'),
      })) ||
      !same()
    )
      return
    if (await action.run(() => api(`${path}/${entry.id}`, { method: 'DELETE', headers: forAccount(user) })))
      list.reload()
  }
  return (
    <Section
      title={t('settings.keys.shared')}
      help={t('settings.keys.sharedHelp')}
      actions={
        <Button disabled={!list.data} onClick={() => setEdit('new')}>
          {t('settings.keys.add')}
        </Button>
      }
    >
      <Alert error={list.error ?? action.error} />
      {!list.data && !list.error && <Loading />}
      {list.data?.keys.length === 0 && <Empty title={t('settings.keys.none')} />}
      {!!list.data?.keys.length && (
        <Panel>
          <Rows label={t('settings.keys.shared')}>
            {list.data.keys.map((entry) => {
              const people = list.data?.members
                .filter((m) => entry.users.includes(m.id))
                .map((m) => m.name || m.email)
                .join(', ')
              return (
                <Row
                  key={entry.id}
                  title={entry.name}
                  detail={t('settings.keys.accessList', {
                    location: t(entry.source === 'onepassword' ? 'settings.keys.onePassword' : 'settings.keys.local'),
                    kind: t(entry.connector ? 'settings.keys.mcp' : 'settings.keys.stored'),
                    people: people || t('settings.keys.nobody'),
                  })}
                  actions={
                    <>
                      {entry.connector && (
                        <Button size="sm" disabled={action.busy} onClick={() => toggleAnswers(entry)}>
                          {t(entry.answers ? 'settings.keys.stopAnswers' : 'settings.keys.acceptAnswers')}
                        </Button>
                      )}
                      <Button size="sm" onClick={() => setEdit(entry)}>
                        {t('settings.keys.manage')}
                      </Button>
                      <Button size="sm" disabled={action.busy} onClick={() => remove(entry)}>
                        {t('settings.keys.remove')}
                      </Button>
                    </>
                  }
                />
              )
            })}
          </Rows>
        </Panel>
      )}
      {edit && list.data && (
        <KeyEditor
          path={path}
          user={user}
          entry={edit === 'new' ? undefined : edit}
          members={list.data.members}
          close={() => setEdit(undefined)}
          reload={list.reload}
        />
      )}
      {dialog}
    </Section>
  )
}

type EditorProps = {
  path: string
  user: number
  entry?: VaultSharedEntry
  members?: Member[]
  close: () => void
  reload: () => void
}
export function KeyEditor({ path, user, entry, members, close, reload }: EditorProps) {
  const t = useT()
  const [same] = useState(() => sameLogin())
  const [name, setName] = useState(entry?.name ?? '')
  const [users, setUsers] = useState(entry?.users ?? [])
  const [connector, setConnector] = useState(entry?.connector ?? false)
  const [endpoint, setEndpoint] = useState('')
  const [tool, setTool] = useState('')
  const [header, setHeader] = useState('bearer')
  const [external, setExternal] = useState(false)
  const reference = useRef<HTMLInputElement>(null)
  const secret = useRef<HTMLInputElement>(null)
  const action = useAction()
  useEffect(() => onSessionChange(close), [close])
  const validName = /^[A-Za-z][A-Za-z0-9_]{0,63}$/.test(name) && !likelyCredential(name)
  const save = async () => {
    if (!same() || (!entry && !secret.current?.reportValidity()) || (external && !reference.current?.reportValidity()))
      return
    const headers = forAccount(user)
    const sent = action.run(async () => {
      if (entry)
        return api(`${path}/${entry.id}`, { method: 'PATCH', headers, body: { version: entry.version, users } })
      const binding = connector ? { endpoint, tool, header } : {}
      const source = external ? { source: 'onepassword', reference: reference.current?.value } : { source: 'local' }
      const shared = members ? { users, ...source, ...binding } : {}
      return api(path, { method: 'POST', headers, body: { name, value: secret.current?.value, ...shared } })
    })
    if (secret.current) secret.current.value = ''
    if (reference.current) reference.current.value = ''
    if ((await sent) && same()) {
      close()
      reload()
    }
  }
  return (
    <Dialog
      open
      onClose={close}
      dismissible={!action.busy}
      title={
        entry
          ? t('settings.keys.manageNamed', { name: entry.name })
          : t(members ? 'settings.keys.add' : 'settings.keys.addPrivate')
      }
      actions={
        <>
          <Button disabled={action.busy} onClick={close}>
            {t('common.cancel')}
          </Button>
          <Button
            variant="primary"
            loading={action.busy}
            disabled={action.busy || !validName || (!entry && connector && (!endpoint || !tool))}
            onClick={save}
          >
            {t('settings.keys.save')}
          </Button>
        </>
      }
    >
      <Alert error={action.error} />
      {!entry && (
        <>
          <Field
            label={t('conversations.composer.keyName')}
            hint={t('settings.keys.labelHint')}
            error={name && !validName ? t('conversations.composer.keyLabelOnly') : undefined}
          >
            <Input
              autoComplete="off"
              maxLength={members ? 40 : 64}
              value={name}
              onPaste={(event) => {
                if (likelyCredential(event.clipboardData.getData('text/plain'))) event.preventDefault()
              }}
              onChange={(event) => setName(event.target.value)}
            />
          </Field>
          {members && (
            <Field label={t('settings.keys.source')}>
              <Select
                disabled={action.busy}
                value={external ? 'onepassword' : 'local'}
                onChange={(event) => {
                  const enabled = event.target.value === 'onepassword'
                  if (secret.current) secret.current.value = ''
                  setExternal(enabled)
                  if (enabled) setConnector(true)
                }}
              >
                <option value="local">{t('settings.keys.local')}</option>
                <option value="onepassword">{t('settings.keys.onePassword')}</option>
              </Select>
            </Field>
          )}
          {external && (
            <>
              <Notice tone="warning">{t('settings.keys.providerHelp')}</Notice>
              <Field required label={t('settings.keys.reference')} hint={t('settings.keys.referenceHint')}>
                <Input ref={reference} type="password" autoComplete="new-password" disabled={action.busy} />
              </Field>
            </>
          )}
          <Field
            key={external ? 'account' : 'local'}
            required
            label={t(external ? 'settings.keys.serviceToken' : 'conversations.composer.requestValue')}
            hint={t('settings.keys.writeOnly')}
          >
            <Input ref={secret} autoComplete="new-password" type="password" disabled={action.busy} />
          </Field>
          {members && (
            <Checkbox
              label={t('settings.keys.connector')}
              disabled={external || action.busy}
              checked={connector}
              onChange={(event) => setConnector(event.target.checked)}
            />
          )}
          {connector && (
            <>
              <Field label={t('settings.keys.endpoint')} hint={t('settings.keys.public')}>
                <Input
                  type="url"
                  autoComplete="off"
                  value={endpoint}
                  onChange={(event) => setEndpoint(event.target.value)}
                />
              </Field>
              <Field label={t('settings.keys.tool')}>
                <Input autoComplete="off" value={tool} onChange={(event) => setTool(event.target.value)} />
              </Field>
              <Field label={t('settings.keys.header')}>
                <Select value={header} onChange={(event) => setHeader(event.target.value)}>
                  <option value="bearer">{t('settings.keys.bearer')}</option>
                  <option value="x-api-key">{t('settings.keys.apiKey')}</option>
                </Select>
              </Field>
            </>
          )}
        </>
      )}
      {members && (
        <>
          <Notice tone="warning">{t(connector ? 'settings.keys.delegation' : 'settings.keys.noTool')}</Notice>
          <fieldset>
            <legend>{t('settings.keys.users')}</legend>
            {members.map((m) => (
              <Checkbox
                key={m.id}
                label={m.name ? `${m.name} (${m.email})` : m.email}
                checked={users.includes(m.id)}
                disabled={!!m.disabled && !users.includes(m.id)}
                onChange={(event) =>
                  setUsers(event.target.checked ? [...users, m.id] : users.filter((id) => id !== m.id))
                }
              />
            ))}
          </fieldset>
        </>
      )}
    </Dialog>
  )
}
