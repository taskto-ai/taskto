import { useLayoutEffect, useRef } from 'react'
import { api, type Me, type RoutineList, ws } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath, useNavigate } from '../router'
import { browserTimeZone } from '../timezone'
import { Badge } from '../ui/Badge'
import { ButtonLink } from '../ui/Button'
import { Details } from '../ui/Details'
import { EmptyState } from '../ui/EmptyState'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { PaneHead, PaneLink } from '../ui/PaneHead'
import { PaperPlane } from '../ui/PaperPlane'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { needsAcceptance, waitsForOwner } from './coding'
import { emptyFields, routineWhen } from './fields'
import { BackLink, Retry, RoutineDetail } from './RoutineDetail'
import { RoutineForm, type ZoneSource } from './RoutineForm'
import { RunState } from './RunState'
import { isOpen, useRunRefresh } from './runRefresh'
import './Routines.css'

export const ROUTINES_ITEM = 'routines'

const ITEM = new RegExp(`^${ROUTINES_ITEM}(:new|:[1-9]\\d*)?$`)

export const isRoutinesItem = (item: string | undefined): item is string => item !== undefined && ITEM.test(item)

export const routinesItem = (part?: number | 'new') => (part === undefined ? ROUTINES_ITEM : `${ROUTINES_ITEM}:${part}`)

type Selected = { kind: 'none' } | { kind: 'new' } | { kind: 'one'; id: number }

function selection(item: string): Selected {
  const part = item.slice(ROUTINES_ITEM.length + 1)
  if (part === '') return { kind: 'none' }
  return part === 'new' ? { kind: 'new' } : { kind: 'one', id: Number(part) }
}

export function RoutinesPage({ workspace, item }: { workspace: number; item: string }) {
  const t = useT()
  const f = useFormat()
  const go = useNavigate()
  const list = useLoad(() => api<RoutineList>(`${ws(workspace)}/routines`).then((r) => r.routines), [workspace])
  useRunRefresh(list, list.data?.some((r) => r.last_run !== null && isOpen(r.last_run)) ?? false)
  const chosen = selection(item)
  const showingList = chosen.kind === 'none'
  const link = (part?: number | 'new') => routePath({ workspace, section: 'conversations', item: routinesItem(part) })
  const back = routePath({ workspace, section: 'conversations' })
  const listPane = useRef<HTMLElement>(null)
  const detailPane = useRef<HTMLElement>(null)
  const pageTitle = useRef<HTMLHeadingElement>(null)
  const previousItem = useRef(item)
  useLayoutEffect(() => {
    const changed = previousItem.current !== item
    previousItem.current = item
    if (!changed) return
    const departing = showingList ? detailPane.current : listPane.current
    const arriving = showingList ? listPane.current : detailPane.current
    const focused = document.activeElement
    if (departing?.getClientRects().length || (focused !== document.body && !departing?.contains(focused))) return
    if (showingList) pageTitle.current?.focus()
    else arriving?.querySelector<HTMLElement>('.ui-routine-back')?.focus()
  }, [item, showingList])

  const backLink = (
    <ButtonLink href={back} icon="back" variant="ghost" size="sm" edge="start">
      {t('routines.backToConversations')}
    </ButtonLink>
  )
  const newLink = (
    <ButtonLink href={link('new')} icon="plus" variant="primary">
      {t('routines.new')}
    </ButtonLink>
  )
  return (
    <div className="ui-routines-layout" data-open={showingList ? 'list' : 'detail'}>
      <section ref={listPane} className="ui-routines-list" aria-label={t('routines.list')}>
        <Page layout={showingList ? 'collection' : 'workspace'}>
          {showingList ? (
            <PageHeader title={t('routines.title')} titleRef={pageTitle} path={backLink} actions={newLink} />
          ) : (
            <PaneHead
              level={2}
              title={t('routines.title')}
              actions={
                <ButtonLink size="sm" href={link('new')} aria-label={t('routines.new')}>
                  {t('routines.newShort')}
                </ButtonLink>
              }
            >
              <PaneLink icon="back" href={back}>
                {t('routines.backToConversations')}
              </PaneLink>
            </PaneHead>
          )}
          {list.error && <Retry message={list.error} onRetry={list.reload} />}
          {list.data === undefined && !list.error && (
            <div className="ui-routines-loading" aria-busy="true">
              <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
              <Skeleton width="70%" />
              <Skeleton width="45%" />
              <Skeleton width="80%" />
            </div>
          )}
          {showingList && list.data?.length === 0 && (
            <EmptyState icon={<PaperPlane landing />} title={t('routines.none')}>
              {t('routines.noneHelp')}
            </EmptyState>
          )}
          {list.data && list.data.length > 0 && (
            <Rows label={t('routines.list')} pane={!showingList}>
              {list.data.map((r) => (
                <Row
                  key={r.id}
                  href={link(r.id)}
                  current={chosen.kind === 'one' && chosen.id === r.id}
                  title={r.title}
                  status={
                    needsAcceptance(r) ? (
                      <Badge tone="warning">{t('routines.coding.toReview')}</Badge>
                    ) : r.paused_at !== null ? (
                      <Badge tone="neutral">{t(r.ended ? 'routines.ended' : 'routines.paused')}</Badge>
                    ) : undefined
                  }
                  actions={
                    waitsForOwner(r.last_run) && (
                      <ButtonLink
                        size="sm"
                        href={routePath({
                          workspace,
                          section: 'conversations',
                          item: String(r.last_run.conversation_id),
                        })}
                        aria-label={t('common.labelFor', { label: t('routines.runs.answer'), name: r.title })}
                      >
                        {t('routines.runs.answer')}
                      </ButtonLink>
                    )
                  }
                  detail={
                    <Details
                      items={[
                        routineWhen(r, f),
                        r.next_run_at && t('routines.next', { when: f.relative(r.next_run_at) }),
                        r.last_run ? (
                          <>
                            {t('routines.last', { when: f.relative(r.last_run.started_at) })}{' '}
                            <RunState run={r.last_run} />{' '}
                            {r.last_run.conversation_id && !waitsForOwner(r.last_run) && (
                              <Link
                                href={routePath({
                                  workspace,
                                  section: 'conversations',
                                  item: String(r.last_run.conversation_id),
                                })}
                              >
                                {t('routines.runs.conversation')}
                              </Link>
                            )}
                          </>
                        ) : (
                          t('routines.neverRan')
                        ),
                      ]}
                    />
                  }
                />
              ))}
            </Rows>
          )}
        </Page>
      </section>
      <section ref={detailPane} className="ui-routines-pane" hidden={showingList}>
        <Page layout="form">
          {chosen.kind === 'new' && (
            <NewRoutine
              workspace={workspace}
              backHref={link()}
              onSaved={(id) => {
                list.reload()
                go(link(id))
              }}
            />
          )}
          {chosen.kind === 'one' && (
            <RoutineDetail
              key={chosen.id}
              workspace={workspace}
              id={chosen.id}
              backHref={link()}
              onChanged={list.reload}
            />
          )}
        </Page>
      </section>
    </div>
  )
}

export function newRoutineZone(
  profile: string | null | undefined,
  browser: string,
): { zone: string; source: ZoneSource } {
  if (profile) return { zone: profile, source: 'profile' }
  if (browser) return { zone: browser, source: 'browser' }
  return { zone: 'UTC', source: 'utc' }
}

function NewRoutine({
  workspace,
  backHref,
  onSaved,
}: {
  workspace: number
  backHref: string
  onSaved: (id: number) => void
}) {
  const t = useT()
  const go = useNavigate()
  const me = useLoad(() => api<Me>('/api/me'), [])
  const zone = newRoutineZone(me.data?.user.time_zone, browserTimeZone())
  return (
    <section className="ui-routine-detail">
      <PageHeader title={t('routines.newTitle')} path={<BackLink href={backHref} />} />
      {me.error && <Notice tone="danger">{me.error}</Notice>}
      {me.data === undefined && !me.error && <Skeleton width="60%" />}
      {me.data && (
        <RoutineForm
          workspace={workspace}
          initial={emptyFields(zone.zone)}
          zoneSource={zone.source}
          submitLabel={t('routines.form.create')}
          onSaved={(r) => onSaved(r.id)}
          onCancel={() => go(backHref)}
        />
      )}
    </section>
  )
}
