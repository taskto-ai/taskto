import {
  createContext,
  lazy,
  type ReactNode,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
} from 'react'
import { type ComputerNode, type ComputerTerminals, forAccount, type NodeList, terminalsPath } from '../api'
import type { LocalTerminalList, TerminalList } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { onSessionChange, sameLogin } from '../session'
import { useComputersHere } from '../settings/hereComputer'
import { IconButton } from '../ui/IconButton'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { ComputerTerminalDialog } from './ComputerTerminalDialog'
import {
  accountName,
  blockedBy,
  type ComputerShell,
  deskShell,
  HOME,
  readFolders,
  readTerminals,
  SIGN_IN,
  shellOf,
} from './computerTerminals'
import { deskApi } from './deskApi'
import { LocalTerminalDialog } from './LocalTerminalDialog'
import { type LocalShell, localDeskShell, pathOf, readLocalTerminals } from './localTerminals'
import './terminal.css'

const Screen = lazy(() => import('./TerminalScreen'))

type Computer = { node: ComputerNode; state: ComputerTerminals }
type Service = {
  workspace: number
  user: number
  container: string[] | null
  local: LocalTerminalList | null
  computers: Computer[]
  login: number
  refresh: () => void
}
const Terminals = createContext<Service | null>(null)

async function readComputers(user: number, known: Computer[]): Promise<Computer[]> {
  const { nodes } = await deskApi<NodeList>('/api/me/nodes', { headers: forAccount(user) })
  const asked = nodes
    .filter((node) => node.confirmed)
    .map(async (node) => {
      const state = await readTerminals(node.id, user).catch(() => known.find((c) => c.node.id === node.id)?.state)
      return state?.enabled ? [{ node, state }] : []
    })
  return (await Promise.all(asked)).flat()
}

export function DeskTerminals({
  workspace,
  user,
  computers,
  children,
}: {
  workspace: number
  user: number
  computers: boolean
  children: ReactNode
}) {
  const [list, setList] = useState<TerminalList>()
  const [local, setLocal] = useState<LocalTerminalList | null>(null)
  const [found, setFound] = useState<Computer[]>([])
  const [login, setLogin] = useState(0)
  const path = terminalsPath(workspace)
  const generation = useRef(0)
  const latest = useRef<Computer[]>([])
  const refresh = useCallback(() => {
    const current = ++generation.current
    const keep =
      <T,>(set: (value: T) => void) =>
      (value: T) => {
        if (current === generation.current) set(value)
      }
    deskApi<TerminalList>(path)
      .then(async (reply) => {
        keep(setList)(reply)
        const own = reply.enabled ? null : await readLocalTerminals(user)
        keep(setLocal)(own?.enabled ? own : null)
      })
      .catch(() => {})
    if (computers)
      readComputers(user, latest.current)
        .then(
          keep((now) => {
            latest.current = now
            setFound(now)
          }),
        )
        .catch(() => {})
  }, [path, user, computers])
  useEffect(() => {
    refresh()
    let mine = sameLogin()
    const forget = () => {
      mine = sameLogin()
      generation.current++
      latest.current = []
      setList(undefined)
      setLocal(null)
      setFound([])
      setLogin((n) => n + 1)
    }
    const elsewhere = () => {
      if (!mine()) forget()
    }
    const stop = onSessionChange(forget)
    window.addEventListener('storage', elsewhere)
    window.addEventListener('focus', refresh)
    return () => {
      generation.current++
      stop()
      window.removeEventListener('storage', elsewhere)
      window.removeEventListener('focus', refresh)
    }
  }, [refresh])
  const container = list?.enabled ? (list.ids ?? []) : null
  return (
    <Terminals.Provider value={{ workspace, user, container, local, computers: found, login, refresh }}>
      {children}
    </Terminals.Provider>
  )
}

function ComputerScreen({
  shell,
  service,
  onDetach,
}: {
  shell: ComputerShell
  service: Service
  onDetach: () => void
}) {
  const t = useT()
  const { node, folder, label } = shell
  const folders = useLoad(
    () => (folder === HOME || label !== undefined ? Promise.resolve([]) : readFolders(node.id, service.user)),
    [node.id, folder, label, service.user],
  )
  const known = label ?? folders.data?.find((f) => f.id === folder)?.label
  return (
    <Screen
      workspace={service.workspace}
      initial={shell.id}
      shell={deskShell(t, { ...shell, label: known }, service.user)}
      onDetach={onDetach}
      onReady={service.refresh}
    />
  )
}

type Target = { container: string } | { local: LocalShell } | { computer: ComputerShell }

export function useDeskTerminal() {
  const service = useContext(Terminals)
  const [target, setTarget] = useState<Target>()
  const [asking, setAsking] = useState<ComputerNode>()
  const [askingHere, setAskingHere] = useState(false)
  const launcher = useRef<HTMLSpanElement>(null)
  const hiding = useRef(false)
  const t = useT()
  const login = service?.login
  const [heldBy, setHeldBy] = useState(login)
  if (heldBy !== login) {
    setHeldBy(login)
    setTarget(undefined)
    setAsking(undefined)
    setAskingHere(false)
  }
  useEffect(() => {
    if (target || !hiding.current) return
    hiding.current = false
    launcher.current?.querySelector('button')?.focus()
  }, [target])
  const { here } = useComputersHere(service?.computers.map((c) => c.node) ?? [])
  if (!service) return {}
  const { local } = service
  const computers = [...service.computers].sort((a, b) => Number(b.node.id === here) - Number(a.node.id === here))
  const first = computers.find((c) => blockedBy(c.state) === null) ?? computers[0]
  const hide = () => {
    hiding.current = true
    setTarget(undefined)
    service.refresh()
  }
  const choices: { key: string; label: string; go: () => void }[] = []
  if (service.container)
    choices.push({ key: 'container', label: t('desk.newTerminal'), go: () => setTarget({ container: '' }) })
  if (local) choices.push({ key: 'local', label: t('desk.localTerminal.new'), go: () => setAskingHere(true) })
  if (first) choices.push({ key: 'computer', label: t('desk.computerTerminal.open'), go: () => setAsking(first.node) })
  for (const id of service.container ?? [])
    choices.push({
      key: id,
      label: t('desk.resumeTerminal', { id: id.slice(0, 6) }),
      go: () => setTarget({ container: id }),
    })
  if (local)
    for (const { id, folder } of local.terminals ?? [])
      choices.push({
        key: id,
        label: t('desk.resumeTerminal', { id: id.slice(0, 6) }),
        go: () => setTarget({ local: { id, path: pathOf(local, folder) } }),
      })
  for (const { node, state } of computers)
    for (const open of state.terminals.filter((x) => x.attachable))
      choices.push({
        key: open.id,
        label:
          open.kind === SIGN_IN
            ? t('desk.computerTerminal.signIn.resume', { account: accountName(t, open.account), computer: node.name })
            : t('desk.computerTerminal.resume', { id: open.id.slice(0, 6), computer: node.name }),
        go: () => setTarget({ computer: shellOf(node, open) }),
      })
  const control = target ? (
    <IconButton size="sm" icon="down" label={t('desk.detachTerminal')} onClick={hide} />
  ) : choices.length > 1 ? (
    <Menu align="end" onOpen={service.refresh}>
      <MenuButton label={t('desk.terminal')} icon="terminal" size="sm" />
      <MenuList>
        {choices.map(({ key, label, go }) => (
          <MenuItem key={key} onSelect={go}>
            {label}
          </MenuItem>
        ))}
      </MenuList>
    </Menu>
  ) : (
    choices[0] && <IconButton size="sm" icon="terminal" label={choices[0].label} onClick={choices[0].go} />
  )
  const button = control && (
    <span className="desk-terminal-launcher" ref={launcher}>
      {control}
    </span>
  )
  const panel = (target || asking || (askingHere && local)) && (
    <>
      {askingHere && local && (
        <LocalTerminalDialog
          list={local}
          user={service.user}
          onClose={() => setAskingHere(false)}
          onChanged={service.refresh}
          onOpened={(opened) => {
            setAskingHere(false)
            setTarget({ local: opened })
            service.refresh()
          }}
        />
      )}
      {asking && (
        <ComputerTerminalDialog
          computers={computers.map((c) => c.node)}
          first={asking}
          workspace={service.workspace}
          user={service.user}
          onClose={() => setAsking(undefined)}
          onChanged={service.refresh}
          onOpened={(computer) => {
            setAsking(undefined)
            setTarget({ computer })
            service.refresh()
          }}
        />
      )}
      {target && (
        <Suspense fallback={<div role="status">{t('desk.terminalConnecting')}</div>}>
          {'container' in target ? (
            <Screen
              workspace={service.workspace}
              initial={target.container}
              onDetach={hide}
              onReady={service.refresh}
            />
          ) : 'local' in target ? (
            <Screen
              workspace={service.workspace}
              initial={target.local.id}
              shell={localDeskShell(t, target.local, service.user)}
              onDetach={hide}
              onReady={service.refresh}
            />
          ) : (
            <ComputerScreen shell={target.computer} service={service} onDetach={hide} />
          )}
        </Suspense>
      )}
    </>
  )
  return { button, panel }
}
