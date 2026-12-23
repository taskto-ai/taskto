import {
  ApiError,
  CLI_PRODUCTS,
  type ComputerNode,
  type ComputerTerminal,
  type ComputerTerminals,
  computerPath,
  computerTerminalsPath,
  forAccount,
  isCliName,
  type NodeFolder,
  type NodeFolders,
} from '../api'
import type { useT } from '../i18n'
import { deskApi } from './deskApi'
import type { DeskShell } from './TerminalScreen'

export const HOME = 'home'
export const SIGN_IN = 'sign_in'

export type Blocked = 'server' | 'offline' | 'unsupported' | 'computer' | 'unknown' | 'settings'

export function blockedBy(state: ComputerTerminals): Blocked | null {
  if (!state.enabled) return 'server'
  if (state.computer === 'offline' || state.computer === 'unsupported') return state.computer
  if (state.computer === 'off') return 'computer'
  if (state.computer !== 'on') return 'unknown'
  return state.on ? null : 'settings'
}

export const readTerminals = (node: number, user: number) =>
  deskApi<ComputerTerminals>(computerTerminalsPath(node), { headers: forAccount(user) })

export const readFolders = async (node: number, user: number): Promise<NodeFolder[]> =>
  (await deskApi<NodeFolders>(`${computerPath(node)}/folders`, { headers: forAccount(user) })).folders

export type ComputerShell = {
  node: Pick<ComputerNode, 'id' | 'name'>
  id: string
  folder: string
  label?: string
  account?: string
}

export const shellOf = (node: ComputerNode, { id, kind, folder, account }: ComputerTerminal): ComputerShell =>
  kind === SIGN_IN ? { node, id, folder: HOME, account } : { node, id, folder }

export function accountName(t: ReturnType<typeof useT>, account: string): string {
  const [cli, number] = account.split('-')
  const name = isCliName(cli) ? CLI_PRODUCTS[cli] : cli
  return number ? t('settings.cliAccounts.accountNumber', { name, number }) : name
}

export function aboutTerminal(t: ReturnType<typeof useT>, computer: string, folder: string, label?: string): string {
  const name = folder === HOME ? t('desk.computerTerminal.yourHome') : label
  return name === undefined
    ? t('desk.computerTerminal.reachAll', { computer })
    : t('desk.computerTerminal.reach', { folder: name, computer })
}

const REASONS = [
  'exited',
  'closed',
  'idle',
  'expired',
  'lost',
  'off',
  'lease',
  'no_grant',
  'removed',
  'signed_out',
  'turned_off',
  'access_lost',
  'server_stopped',
  'failed',
] as const

const endTerminal = (node: number, id: string, user: number) =>
  deskApi<void>(`${computerTerminalsPath(node)}/${id}`, { method: 'DELETE', headers: forAccount(user) }).catch(
    (e: unknown) => {
      if (!(e instanceof ApiError && e.code === 'node_terminal_not_found')) throw e
    },
  )

export function deskShell(t: ReturnType<typeof useT>, shell: ComputerShell, user: number): DeskShell {
  const plain = plainShell(t, shell, user)
  if (shell.account === undefined) return plain
  const names = { account: accountName(t, shell.account), computer: shell.node.name }
  return {
    ...plain,
    name: t('desk.computerTerminal.signIn.name', names),
    about: t('desk.computerTerminal.signIn.about', names),
    endWarning: t('desk.computerTerminal.signIn.endWarning'),
    endings: { ...plain.endings, exited: t('desk.computerTerminal.signIn.exited') },
  }
}

function plainShell(t: ReturnType<typeof useT>, { node, id, folder, label }: ComputerShell, user: number): DeskShell {
  const computer = node.name
  return {
    id,
    live: `${computerTerminalsPath(node.id)}/${id}/live`,
    name: t('desk.computerTerminal.name', { computer }),
    about: aboutTerminal(t, computer, folder, label),
    end: () => endTerminal(node.id, id, user),
    endWarning: t('desk.computerTerminal.endWarning'),
    detached: t('desk.computerTerminal.detached', { computer }),
    gone: t('desk.computerTerminal.gone'),
    endings: Object.fromEntries(REASONS.map((r) => [r, t(`desk.computerTerminal.ended.${r}`, { computer })])),
  }
}
