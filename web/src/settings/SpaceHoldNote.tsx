import { type AgentPolicySpaces, agentPolicyPath, api, type LegalHoldList, legalHoldsPath } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Notice } from '../ui/Notice'

export function SpaceHoldNote({ workspace, space }: { workspace: number; space: number }) {
  const t = useT()
  const holds = useLoad(
    () => api<LegalHoldList>(`${legalHoldsPath(workspace)}?state=in_force`).then((r) => r.holds),
    [workspace],
  )
  const choices = useLoad(
    () => api<AgentPolicySpaces>(`${agentPolicyPath(workspace)}/spaces`).then((r) => r.spaces),
    [workspace],
  )
  const generation = choices.data?.find((s) => s.id === space)?.generation
  const count =
    generation === undefined
      ? 0
      : (holds.data?.filter((h) => h.kind === 'space' && h.space_id === space && h.space_generation === generation)
          .length ?? 0)
  if (count === 0) return null
  return (
    <Notice tone="warning" title={t('settings.legalHolds.spaceNoteTitle')}>
      <p>{t('settings.legalHolds.spaceNoteBody', { count })}</p>
      <p>
        <Link href={routePath({ workspace, section: 'admin', item: 'legal-holds' })}>
          {t('settings.legalHolds.spaceNoteLink')}
        </Link>
      </p>
    </Notice>
  )
}
