import type { ModelEntry, ModelProvider } from './ModelPicker'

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

const everyModel = (providers: ModelProvider[] | undefined) =>
  (providers ?? []).flatMap((p) => [...p.models, ...(p.listed ?? [])].map((m) => stateOf(p, m)))

export const hasReadyModel = (providers: ModelProvider[] | undefined) =>
  everyModel(providers).some((s) => s === 'ready')

export const hasModelChoices = (providers: ModelProvider[] | undefined) =>
  everyModel(providers).some((s) => s !== 'unavailable')
