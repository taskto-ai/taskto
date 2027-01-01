import { type FormEvent, useEffect, useRef, useState } from 'react'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { useConfirm } from '../ui/ConfirmDialog'
import { EmptyState } from '../ui/EmptyState'
import { Panel } from '../ui/Panel'
import { AgentMark } from '../ui/providerMarks/ProviderMark'
import { Row, Rows } from '../ui/Rows'
import { Switch } from '../ui/Switch'
import type { Bridge, Folder, SignIn } from './bridge'
import { usePanelT } from './i18n'
import { ActionError, Loaded, Section, useAct, useReply } from './parts'

export function Folders({ bridge, readOnly, asked }: { bridge: Bridge; readOnly: boolean; asked: number }) {
  const t = usePanelT()
  const folders = useReply(bridge.folders)
  const act = useAct()
  const picking = useAct()
  const [dialog, confirm] = useConfirm()
  const [path, setPath] = useState('')
  const [write, setWrite] = useState(false)
  const title = useRef<HTMLHeadingElement>(null)
  useEffect(() => {
    if (asked > 0) title.current?.focus()
  }, [asked])
  const add = async (e: FormEvent) => {
    e.preventDefault()
    const added = await act.run(() => bridge.addFolder(path, write))
    if (!added) return
    setPath((now) => (now === path ? '' : now))
    setWrite((now) => (now === write ? false : now))
    await folders.reload()
  }
  const choose = async () => {
    let chosen = ''
    await picking.run(async () => {
      chosen = await bridge.chooseFolder()
    })
    if (chosen) setPath(chosen)
  }
  const remove = async (folder: Folder) => {
    const yes = await confirm({
      title: t('panel.folders.removeTitle', { name: folder.label }),
      body: t('panel.folders.removeText'),
      confirmLabel: t('panel.folders.remove'),
      tone: 'danger',
    })
    if (!yes || !(await act.run(() => bridge.removeFolder(folder.id)))) return
    if (folders.data) folders.put(folders.data.filter((kept) => kept.id !== folder.id))
    await folders.reload()
    title.current?.focus()
  }
  return (
    <Section title={t('panel.folders.title')} help={t('panel.folders.help')} titleRef={title}>
      {dialog}
      <Loaded reply={folders}>
        {(list) =>
          list.length === 0 ? (
            <EmptyState title={t('panel.folders.none')}>{t('panel.folders.noneText')}</EmptyState>
          ) : (
            <Panel>
              <Rows label={t('panel.folders.title')}>
                {list.map((folder) => (
                  <Row
                    key={folder.id}
                    title={folder.label}
                    detail={folder.path}
                    status={
                      <Badge icon={folder.write ? 'edit' : 'lock'}>
                        {t(folder.write ? 'panel.folders.readWrite' : 'panel.folders.readOnly')}
                      </Badge>
                    }
                    actions={
                      !readOnly && (
                        <Button
                          size="sm"
                          aria-label={t('panel.folders.removeNamed', { name: folder.label })}
                          onClick={() => remove(folder)}
                        >
                          {t('panel.folders.remove')}
                        </Button>
                      )
                    }
                  />
                ))}
              </Rows>
            </Panel>
          )
        }
      </Loaded>
      <ActionError error={act.error ?? picking.error} />
      {!readOnly && (
        <form className="desktop-panel-form" onSubmit={add}>
          <div className="desktop-panel-actions">
            <Button icon="folder" loading={picking.busy} onClick={choose}>
              {t(path ? 'panel.folders.chooseOther' : 'panel.folders.choose')}
            </Button>
            <span role="status">{path && t('panel.folders.chosen', { path })}</span>
          </div>
          {path && (
            <>
              <Checkbox label={t('panel.folders.write')} checked={write} onChange={(e) => setWrite(e.target.checked)} />
              <Button type="submit" loading={act.busy}>
                {t('panel.folders.add')}
              </Button>
            </>
          )}
        </form>
      )}
    </Section>
  )
}

const CLI_NAMES: Record<string, string> = { claude: 'Claude Code', codex: 'Codex', grok: 'Grok Build' }

const SIGN_IN_TONES: Record<SignIn['state'], BadgeTone> = {
  signed_in: 'success',
  signed_out: 'warning',
  unknown: 'neutral',
}

export function SignIns({ bridge }: { bridge: Bridge }) {
  const t = usePanelT()
  const signIns = useReply(bridge.signIns)
  return (
    <Section
      title={t('panel.signIns.title')}
      help={t('panel.signIns.help')}
      actions={
        signIns.data && (
          <Button loading={signIns.loading} onClick={signIns.reload}>
            {t('panel.signIns.again')}
          </Button>
        )
      }
    >
      <Loaded reply={signIns} rows={3}>
        {(list) =>
          list.length === 0 ? (
            <EmptyState title={t('panel.signIns.none')}>{t('panel.signIns.noneText')}</EmptyState>
          ) : (
            <Panel>
              <Rows label={t('panel.signIns.title')}>
                {list.map((item) => (
                  <Row
                    key={item.cli}
                    leading={<AgentMark cli={item.cli} />}
                    title={CLI_NAMES[item.cli] ?? item.cli}
                    status={
                      <Badge tone={item.installed ? SIGN_IN_TONES[item.state] : 'neutral'}>
                        {t(item.installed ? `panel.signIns.${item.state}` : 'panel.signIns.missing')}
                      </Badge>
                    }
                  />
                ))}
              </Rows>
            </Panel>
          )
        }
      </Loaded>
    </Section>
  )
}

export function Terminal({ bridge, readOnly }: { bridge: Bridge; readOnly: boolean }) {
  const t = usePanelT()
  const terminal = useReply(bridge.terminal)
  const act = useAct()
  const [wanted, setWanted] = useState<boolean | null>(null)
  const change = async (on: boolean) => {
    if (act.busy) return
    setWanted(on)
    if (await act.run(() => bridge.setTerminal(on))) terminal.put(on)
    await terminal.reload()
    setWanted(null)
  }
  return (
    <Section title={t('panel.terminal.title')}>
      <Loaded reply={terminal} rows={1}>
        {(on) => (
          <div className="desktop-panel-switch">
            <Switch
              label={t('panel.terminal.label')}
              checked={wanted ?? on}
              disabled={readOnly}
              aria-describedby="desktop-panel-terminal-hint"
              onChange={(e) => change(e.target.checked)}
            />
            <p className="desktop-panel-hint" id="desktop-panel-terminal-hint">
              {t('panel.terminal.hint')}
            </p>
          </div>
        )}
      </Loaded>
      <ActionError error={act.error} />
    </Section>
  )
}
