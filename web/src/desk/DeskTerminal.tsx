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
import { terminalsPath } from '../api'
import type { TerminalList } from '../api.gen'
import { useT } from '../i18n'
import { onSessionChange } from '../session'
import { IconButton } from '../ui/IconButton'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { deskApi } from './deskApi'
import './terminal.css'

const Screen = lazy(() => import('./TerminalScreen'))
const Terminals = createContext<{ workspace: number; ids: string[]; refresh: () => void } | null>(null)

export function DeskTerminals({ workspace, children }: { workspace: number; children: ReactNode }) {
  const [list, setList] = useState<TerminalList>()
  const path = terminalsPath(workspace)
  const generation = useRef(0)
  const refresh = useCallback(() => {
    const current = ++generation.current
    deskApi<TerminalList>(path)
      .then((reply) => {
        if (current === generation.current) setList(reply)
      })
      .catch(() => {})
  }, [path])
  useEffect(() => {
    refresh()
    const stop = onSessionChange(() => {
      generation.current++
      setList(undefined)
    })
    window.addEventListener('focus', refresh)
    return () => {
      generation.current++
      stop()
      window.removeEventListener('focus', refresh)
    }
  }, [refresh])
  return (
    <Terminals.Provider value={list?.enabled ? { workspace, ids: list.ids ?? [], refresh } : null}>
      {children}
    </Terminals.Provider>
  )
}

export function useDeskTerminal() {
  const service = useContext(Terminals)
  const [target, setTarget] = useState<string>()
  const t = useT()
  useEffect(() => {
    if (!service) setTarget(undefined)
  }, [service])
  const hide = () => {
    setTarget(undefined)
    service?.refresh()
  }
  if (!service) return {}
  const button =
    target !== undefined ? (
      <IconButton size="sm" icon="down" label={t('desk.detachTerminal')} onClick={hide} />
    ) : service.ids.length ? (
      <Menu align="end" onOpen={service.refresh}>
        <MenuButton label={t('desk.terminal')} icon="terminal" size="sm" />
        <MenuList>
          <MenuItem onSelect={() => setTarget('')}>{t('desk.newTerminal')}</MenuItem>
          {service.ids.map((id) => (
            <MenuItem key={id} onSelect={() => setTarget(id)}>
              {t('desk.resumeTerminal', { id: id.slice(0, 6) })}
            </MenuItem>
          ))}
        </MenuList>
      </Menu>
    ) : (
      <IconButton size="sm" icon="terminal" label={t('desk.newTerminal')} onClick={() => setTarget('')} />
    )
  const panel = target !== undefined && (
    <Suspense fallback={<div role="status">{t('desk.terminalConnecting')}</div>}>
      <Screen workspace={service.workspace} initial={target} onDetach={hide} onReady={service.refresh} />
    </Suspense>
  )
  return { button, panel }
}
