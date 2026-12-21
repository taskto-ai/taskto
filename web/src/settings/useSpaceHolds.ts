import { type AgentPolicySpaces, agentPolicyPath, api, type LegalHoldList, legalHoldsPath } from '../api'
import { useLoad } from '../load'

export function useSpaceHolds(workspace: number, space: number) {
  const holds = useLoad(
    () => api<LegalHoldList>(`${legalHoldsPath(workspace)}?state=in_force`).then((r) => r.holds),
    [workspace],
  )
  const choices = useLoad(
    () => api<AgentPolicySpaces>(`${agentPolicyPath(workspace)}/spaces`).then((r) => r.spaces),
    [workspace],
  )
  const generation = choices.data?.find((s) => s.id === space)?.generation
  if (generation === undefined || holds.data === undefined) return null
  return holds.data.filter((h) => h.kind === 'space' && h.space_id === space && h.space_generation === generation)
    .length
}
