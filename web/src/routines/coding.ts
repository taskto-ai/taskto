import {
  api,
  CLI_PRODUCTS,
  type CliName,
  cliAccountTitle,
  cliOfProvider,
  type Routine,
  type RoutineCodingAgent,
  type RoutineCodingAgentList,
  type RoutineRun,
  ws,
} from '../api'
import { has, type Key, type T } from '../i18n'
import { useLoad } from '../load'
import { modelKey } from './fields'

export type CodingCli = 'claude' | 'codex'
export type ModelChoice = { provider: string; model: string; account: string }

const isCodingCli = (cli: CliName | null): cli is CodingCli => cli === 'claude' || cli === 'codex'

export function codingCli(provider: string): CodingCli | null {
  const cli = cliOfProvider(provider)
  return isCodingCli(cli) ? cli : null
}

export function choiceOf(key: string): ModelChoice {
  const [provider, model, account = ''] = key ? (JSON.parse(key) as [string, string, string?]) : ['', '']
  return { provider, model, account }
}

export const useCodingAgents = (workspace: number, wanted = true) =>
  useLoad(
    () =>
      wanted
        ? api<RoutineCodingAgentList>(`${ws(workspace)}/routines/coding-agents`).then((r) => r.agents)
        : Promise.resolve([]),
    [workspace, wanted],
  )

export const agentOf = (agents: RoutineCodingAgent[] | undefined, cli: string | null) =>
  agents?.find((a) => a.cli === cli)

export const agentName = (agent: Pick<RoutineCodingAgent, 'cli'>) => CLI_PRODUCTS[agent.cli as CliName] ?? agent.cli

export function firstChoice(agent: RoutineCodingAgent): string {
  const account = agent.accounts.length === 1 ? agent.accounts[0].account : undefined
  return modelKey(`cli-${agent.cli}`, agent.models[0] ?? 'default', account)
}

export function withOnlyAccount(key: string, agent: RoutineCodingAgent | undefined): string {
  const { provider, model, account } = choiceOf(key)
  if (account || agent?.state !== 'ready' || agent.accounts.length !== 1) return key
  return modelKey(provider, model, agent.accounts[0].account)
}

export function usable(key: string, agent: RoutineCodingAgent | undefined): boolean {
  const { model, account } = choiceOf(key)
  return (
    agent?.state === 'ready' &&
    agent.models.includes(model) &&
    agent.accounts.some((known) => known.account === account)
  )
}

export function accountOptions(t: T, agent: RoutineCodingAgent) {
  const titles = agent.accounts.map((a) =>
    cliAccountTitle({ name: agentName(agent), label: a.label, slot: a.number } as Parameters<
      typeof cliAccountTitle
    >[0]),
  )
  return agent.accounts.map((a, i) => ({
    value: a.account,
    label:
      titles.filter((title) => title === titles[i]).length > 1
        ? t('settings.cliAccounts.accountNumber', { name: titles[i], number: a.number })
        : titles[i],
  }))
}

export function stateText(t: T, state: string, agents: string): string {
  const key = `routines.coding.state.${state}`
  return has(key) ? t(key as Key, { agents }) : t('routines.coding.state.other', { agents })
}

export const needsAcceptance = (r: Pick<Routine, 'model' | 'accepted_at' | 'paused_at'>) =>
  !r.accepted_at && (Boolean(r.model.account) || (r.paused_at !== null && codingCli(r.model.provider) !== null))

export type Blockage = 'state' | 'account' | 'model'

export function blockage(model: Routine['model'], agent: RoutineCodingAgent | undefined): Blockage | null {
  if (!agent) return null
  if (agent.state !== 'ready' && agent.state !== 'not_connected') return 'state'
  if (!agent.accounts.some((a) => a.account === model.account)) return 'account'
  return agent.models.includes(model.model_id) ? null : 'model'
}

export const asksOutOfReach = (run: RoutineRun | null | undefined) =>
  run?.waiting === 'approval' && run.conversation_id === null

export const waitsForOwner = (run: RoutineRun | null | undefined): run is RoutineRun & { conversation_id: number } =>
  run?.waiting === 'approval' && run.conversation_id !== null
