import { ApiError, forAccount, LOCAL_TERMINALS } from '../api'
import type { LocalTerminalList } from '../api.gen'
import type { useT } from '../i18n'
import { deskApi } from './deskApi'
import type { DeskShell } from './TerminalScreen'

export type LocalShell = { id: string; path: string }

export const readLocalTerminals = (user: number) =>
  deskApi<LocalTerminalList>(LOCAL_TERMINALS, { headers: forAccount(user) })

export const pathOf = (list: LocalTerminalList, folder: string) =>
  list.folders?.find((f) => f.id === folder)?.path ?? ''

const SHARED = ['exited', 'closed', 'idle', 'expired', 'signed_out', 'server_stopped'] as const
const OWN = ['lost', 'another_account'] as const

const endTerminal = (id: string, user: number) =>
  deskApi<void>(`${LOCAL_TERMINALS}/${id}`, { method: 'DELETE', headers: forAccount(user) }).catch((e: unknown) => {
    if (!(e instanceof ApiError && e.code === 'not_found')) throw e
  })

export function localDeskShell(t: ReturnType<typeof useT>, { id, path }: LocalShell, user: number): DeskShell {
  return {
    id,
    live: `${LOCAL_TERMINALS}/${id}/live`,
    name: t('desk.localTerminal.name'),
    about: t('desk.localTerminal.about', { path }),
    end: () => endTerminal(id, user),
    endWarning: t('desk.computerTerminal.endWarning'),
    detached: t('desk.localTerminal.detached'),
    gone: t('desk.computerTerminal.gone'),
    endings: Object.fromEntries([
      ...SHARED.map((r) => [r, t(`desk.computerTerminal.ended.${r}`)]),
      ...OWN.map((r) => [r, t(`desk.localTerminal.ended.${r}`)]),
    ]),
  }
}
