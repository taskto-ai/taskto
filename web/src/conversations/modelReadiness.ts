import type { ModelEntry, ModelProvider, ModelRef } from './ModelPicker'

export type ModelState = 'ready' | 'needs_setup' | 'unavailable'

export type ModelReason =
  | 'no_models'
  | 'cli_off'
  | 'cli_no_boundary'
  | 'cli_not_installed'
  | 'cli_not_connected'
  | 'cli_reconnect'
  | 'cli_shared_none'
  | 'cli_shared_unusable'
  | 'cli_model_pinned'
  | 'cli_elsewhere'
  | 'cli_computer_offline'
  | 'computer_offline'
  | 'computer_paused'
  | 'computer_unsafe'

export const stateOf = (p: ModelProvider, m: ModelEntry): ModelState => m.state ?? p.state ?? 'ready'

export const reasonOf = (p: ModelProvider, m: ModelEntry): ModelReason | undefined =>
  stateOf(p, m) === 'ready' ? undefined : (m.reason ?? p.reason)

export const TOOLS_OFF = ['unsupported', 'context_small', 'context_unknown'] as const

export const onComputer = (p: Pick<ModelProvider, 'scope'>) => p.scope === 'computer'

export const withoutComputers = (providers: ModelProvider[], keep?: string) =>
  providers.filter((p) => !onComputer(p) || p.provider === keep)

export const toolsOffOf = (m: ModelEntry) =>
  m.tools_off ? (TOOLS_OFF.find((reason) => reason === m.tools_off) ?? 'unsupported') : undefined

export const toolsOffKey = (p: Pick<ModelProvider, 'program'>, why: (typeof TOOLS_OFF)[number]) =>
  p.program === 'other' && why !== 'context_small'
    ? (`conversations.model.toolsOffOther.${why}` as const)
    : (`conversations.model.toolsOff.${why}` as const)

export const beingRead = (providers: ModelProvider[] | undefined, model: ModelRef | undefined) => {
  const owner = providers?.find((p) => onComputer(p) && p.provider === model?.provider)
  const entry = owner?.models.find((m) => m.id === model?.model_id)
  return Boolean(owner && entry && stateOf(owner, entry) === 'ready' && toolsOffOf(entry) === 'context_unknown')
}

const everyModel = (providers: ModelProvider[] | undefined) =>
  (providers ?? []).flatMap((p) => [...p.models, ...(p.listed ?? [])].map((m) => stateOf(p, m)))

export const hasReadyModel = (providers: ModelProvider[] | undefined) =>
  everyModel(providers).some((s) => s === 'ready')

export const hasModelChoices = (providers: ModelProvider[] | undefined) =>
  everyModel(providers).some((s) => s !== 'unavailable')
