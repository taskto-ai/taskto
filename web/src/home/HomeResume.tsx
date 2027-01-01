import { useRef } from 'react'
import { api, type ConversationListItem, type HomeItem, ws } from '../api'
import { lastBuilderConversation, readBuilderResult, readBuilderSession, useRecheck } from '../apps/builderSession'
import { builderPath, builderResultPath } from '../apps/route'
import { checkDestination } from '../apps/WhereChoice'
import { useOnline } from '../connection'
import { conversationTitle } from '../conversations/title'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { routePath } from '../router'
import { Button } from '../ui/Button'
import { Icon } from '../ui/Icon'
import { Row, Rows } from '../ui/Rows'
import { HomeCard, RowsSkeleton } from './HomeCard'

export function HomeResume({
  workspace,
  pins,
  agents = false,
}: {
  workspace: number
  pins: HomeItem[]
  agents?: boolean
}) {
  const t = useT()
  const online = useOnline()
  const heading = useRef<HTMLHeadingElement>(null)
  return (
    <HomeCard title={t('home.resume.title')} titleRef={heading} className="ui-home-recent">
      {online ? (
        <ResumeRows
          key={workspace}
          workspace={workspace}
          pins={pins}
          agents={agents}
          onRetry={() => heading.current?.focus()}
        />
      ) : (
        <p className="ui-home-quiet" role="status">
          {t('home.resume.offline')}
        </p>
      )}
    </HomeCard>
  )
}

async function resumeBuilder(workspace: number, owner: ConversationListItem, pins: HomeItem[]) {
  const session = readBuilderSession(workspace, owner.id)
  if (session?.conversationCreatedAt !== owner.created_at) return null
  const { space, app, appCreatedAt } = session
  const pinned = pins.some((pin) => pin.state === 'ready' && pin.space_id === space && pin.app_id === app)
  const [destination, result] = await Promise.allSettled([
    checkDestination(workspace, space),
    app && appCreatedAt && !pinned ? readBuilderResult(workspace, space, app, appCreatedAt) : undefined,
  ])
  return {
    owner: destination.status === 'fulfilled' && destination.value ? owner : null,
    result: result.status === 'fulfilled' ? result.value : null,
    unavailable:
      destination.status === 'rejected' ||
      result.status === 'rejected' ||
      (destination.status === 'fulfilled' && !destination.value) ||
      (result.status === 'fulfilled' && result.value === null),
  }
}

function waitingFirst(items: ConversationListItem[]) {
  return [
    ...items.filter((item) => item.pending_questions > 0),
    ...items.filter((item) => !(item.pending_questions > 0)),
  ]
}

function ResumeRows({
  workspace,
  pins,
  agents,
  onRetry,
}: {
  workspace: number
  pins: HomeItem[]
  agents: boolean
  onRetry: () => void
}) {
  const t = useT()
  const mounted = useMounted()
  const pinKeys = pins
    .filter((pin) => pin.state === 'ready')
    .map((pin) => `${pin.space_id}:${pin.app_id}`)
    .sort()
    .join(',')
  const work = useLoad(async () => {
    const list = await api<{ conversations: ConversationListItem[] }>(`${ws(workspace)}/conversations`).catch(
      () => null,
    )
    if (!list || !mounted.current) return null
    const owned = list.conversations.filter(
      (item) => item.workspace_id === workspace && item.role === 'owner' && !item.archived_at,
    )
    const last = lastBuilderConversation(workspace)
    const owner = owned.find((item) => item.id === last)
    const builder = owner ? await resumeBuilder(workspace, owner, pins) : null
    return {
      active: waitingFirst(owned.filter((item) => item.running && item.id !== builder?.owner?.id)).slice(0, 3),
      idle: owned.every((item) => !item.running && !item.state_unknown && !item.state_unchecked),
      builder,
      last,
      unavailable: Boolean(builder?.unavailable) || owned.some((item) => item.state_unknown),
    }
  }, [workspace, pinKeys])
  useRecheck(work.reload, true)
  const data = work.data
  const pinnedNow = pins.some(
    (pin) =>
      pin.state === 'ready' &&
      pin.space_id === data?.builder?.result?.space_id &&
      pin.app_id === data?.builder?.result?.id,
  )
  const result = pinnedNow ? null : data?.builder?.result
  const owner = data?.builder?.owner
  const hasRows = Boolean(owner || result || data?.active.length)
  const unavailable = Boolean(data === null || data?.unavailable)
  const sayIdle = Boolean(agents && data?.idle)
  return (
    <div aria-busy={work.loading || undefined}>
      {work.loading && data === undefined && <RowsSkeleton widths={['40%']} />}
      {hasRows && (
        <Rows>
          {owner && (
            <Row
              title={<bdi>{conversationTitle(owner)}</bdi>}
              status={t('home.resume.builder')}
              leading={<Icon name="apps" size={18} />}
              href={builderPath(workspace, { kind: 'conversation', conversation: owner.id })}
            />
          )}
          {result && data?.last && (
            <Row
              title={<bdi>{result.name}</bdi>}
              status={t('home.resume.result')}
              leading={<Icon name="apps" size={18} />}
              href={builderResultPath(workspace, data.last)}
            />
          )}
          {data?.active.map((item) => (
            <Row
              key={item.id}
              title={<bdi>{conversationTitle(item)}</bdi>}
              status={t(item.pending_questions ? 'home.resume.waiting' : 'home.resume.running')}
              leading={<Icon name="conversations" size={18} />}
              href={routePath({ workspace, section: 'conversations', item: String(item.id) })}
            />
          ))}
        </Rows>
      )}
      {unavailable && (
        <div className="ui-home-retry">
          <p className="ui-home-quiet" role="status">
            {t('home.resume.unavailable')}
          </p>
          <Button
            size="sm"
            variant="ghost"
            edge="end"
            loading={work.loading}
            onClick={() => {
              onRetry()
              work.reload()
            }}
          >
            {t('home.resume.retry')}
          </Button>
        </div>
      )}
      {data && !unavailable && (sayIdle || !hasRows) && (
        <p className="ui-home-quiet">{t(sayIdle ? 'home.resume.idle' : 'home.resume.empty')}</p>
      )}
    </div>
  )
}
