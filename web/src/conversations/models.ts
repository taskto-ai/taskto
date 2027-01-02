import { api, ws } from '../api'
import { useLoad } from '../load'
import type { ModelProvider } from './ModelPicker'

type Models = { providers: ModelProvider[]; policy_leaves_none?: boolean }

export function useModels(workspace: number) {
  const { data, ...load } = useLoad(() => api<Models>(`${ws(workspace)}/models`), [workspace])
  return { ...load, data: data?.providers, policyLeavesNone: data?.policy_leaves_none ?? false }
}
