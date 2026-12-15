import { type Ref, useId, useState } from 'react'
import { api, type HomeItem, type RecentConversations as RecentList, ws } from '../api'
import { AppAvatar } from '../apps/AppAvatar'
import { appPath } from '../apps/route'
import { conversationTitle } from '../conversations/title'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { routePath } from '../router'
import { initialsAmong } from '../ui/Avatar'
import { Button, ButtonLink } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import type { Run } from './HomePage'
import { HomeResume } from './HomeResume'
import { itemKey } from './WidgetCard'

const builtIns = ['conversations', 'knowledge', 'boards', 'resume'] as const
const icons = { conversations: 'conversations', knowledge: 'knowledge', boards: 'boards', resume: 'clock' } as const
const labels = {
  resume: 'home.resume.title',
  conversations: 'home.recentChats',
  knowledge: 'shell.sections.knowledge',
  boards: 'shell.sections.boards',
} as const

export function HomeBuiltInOptions({
  selected,
  workspace,
  heading,
  run,
}: {
  selected: string[]
  workspace: number
  heading: Ref<HTMLHeadingElement>
  run: Run
}) {
  const t = useT()
  const id = useId()
  const [changing, setChanging] = useState<string | null>(null)
  return (
    <section className="ui-home-section" aria-labelledby={id}>
      <Heading level={2} id={id} ref={heading} tabIndex={-1}>
        {t('home.builtIns')}
      </Heading>
      <Panel>
        <Rows label={t('home.builtIns')}>
          {builtIns.map((kind) => {
            const name = t(labels[kind])
            const placed = selected.includes(kind)
            return (
              <Row
                key={kind}
                title={name}
                detail={t(`home.builtInHelp.${kind}`)}
                leading={<Icon name={icons[kind]} />}
                actions={
                  <Button
                    size="sm"
                    loading={changing === kind}
                    disabled={changing !== null && changing !== kind}
                    aria-label={t(placed ? 'home.removeNamed' : 'home.addNamed', { name })}
                    onClick={async () => {
                      setChanging(kind)
                      await run(
                        () =>
                          api(`${ws(workspace)}/home/built-ins/${kind}`, {
                            method: placed ? 'DELETE' : 'PUT',
                            body: {},
                          }),
                        { message: t(placed ? 'home.announce.removed' : 'home.announce.added', { name }) },
                      )
                      setChanging(null)
                    }}
                  >
                    {t(placed ? 'home.remove' : 'home.addShort')}
                  </Button>
                }
              />
            )
          })}
        </Rows>
      </Panel>
    </section>
  )
}

export function HomeBuiltIns({
  workspace,
  selected,
  pins,
  placedPins,
}: {
  workspace: number
  selected: string[]
  pins: HomeItem[]
  placedPins: HomeItem[]
}) {
  const t = useT()
  const shortcuts = (['knowledge', 'boards'] as const).filter((kind) => selected.includes(kind))
  return (
    <>
      {shortcuts.length > 0 && (
        <nav className="ui-home-shortcuts" aria-label={t('home.shortcuts')}>
          {shortcuts.map((section) => (
            <ButtonLink key={section} icon={section} href={routePath({ workspace, section })}>
              {t(labels[section])}
            </ButtonLink>
          ))}
        </nav>
      )}
      {pins.length > 0 && <HomePins workspace={workspace} pins={pins} />}
      {selected.includes('resume') && <HomeResume workspace={workspace} pins={placedPins} />}
      {selected.includes('conversations') && <RecentConversations workspace={workspace} />}
    </>
  )
}

function HomePins({ workspace, pins }: { workspace: number; pins: HomeItem[] }) {
  const t = useT()
  const id = useId()
  const names = pins.map((pin) => pin.label || pin.app_name)
  const letters = initialsAmong(names)
  return (
    <section className="ui-home-section ui-home-pins" aria-labelledby={id}>
      <div className="ui-home-section-bar">
        <Heading level={2} id={id}>
          {t('home.yourApps')}
        </Heading>
        <ButtonLink size="sm" variant="ghost" href={routePath({ workspace, section: 'apps' })}>
          {t('home.allApps')} <Icon name="move" size={16} />
        </ButtonLink>
      </div>
      <Rows>
        {pins.map((pin, i) => (
          <Row
            key={itemKey(pin)}
            title={<bdi>{names[i]}</bdi>}
            leading={<AppAvatar name={names[i]} letters={letters[i]} icon={pin.app_icon} decorative />}
            detail={t('home.open')}
            status={<Icon name="chevron-end" size={16} />}
            href={appPath(workspace, pin.space_id, pin.app_id, pin.screen)}
          />
        ))}
      </Rows>
    </section>
  )
}

function RecentConversations({ workspace }: { workspace: number }) {
  const t = useT()
  const id = useId()
  const f = useFormat()
  const path = (id?: number) =>
    routePath({ workspace, section: 'conversations', item: id === undefined ? undefined : String(id) })
  const recent = useLoad(
    () => api<RecentList>(`${ws(workspace)}/conversations/recent`).then((r) => r.conversations),
    [workspace],
  )
  return (
    <section className="ui-home-section ui-home-recent" aria-labelledby={id} aria-busy={recent.loading || undefined}>
      <div className="ui-home-section-bar">
        <Heading level={2} id={id}>
          {t('home.recentChats')}
        </Heading>
        <ButtonLink size="sm" variant="ghost" href={path()}>
          {t('home.viewAll')} <Icon name="move" size={16} />
        </ButtonLink>
      </div>
      {recent.error && <Notice tone="danger">{recent.error}</Notice>}
      {recent.loading && !recent.data && <Skeleton width="40%" />}
      {recent.data?.length === 0 && <p className="ui-home-help">{t('conversations.none')}</p>}
      {Boolean(recent.data?.length) && (
        <Rows label={t('home.recentChats')}>
          {recent.data?.map((item) => (
            <Row
              key={item.id}
              href={path(item.id)}
              title={<bdi>{conversationTitle(item)}</bdi>}
              leading={<Icon name="conversations" size={18} />}
              status={item.updated_at && <time dateTime={item.updated_at}>{f.date(item.updated_at)}</time>}
            />
          ))}
        </Rows>
      )}
    </section>
  )
}
