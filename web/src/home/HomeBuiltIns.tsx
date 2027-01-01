import { type Ref, useId, useState } from 'react'
import { api, type Conversation, type HomeItem, type RecentConversations as RecentList, ws } from '../api'
import { AppAvatar } from '../apps/AppAvatar'
import { appPath } from '../apps/route'
import { conversationTitle } from '../conversations/title'
import { useT } from '../i18n'
import { type Loaded, useLoad } from '../load'
import { Link, routePath } from '../router'
import { initialsAmong } from '../ui/Avatar'
import { Button, ButtonLink } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { ShortDate } from './greeting'
import { HomeCard, HomeCardLink, RowsSkeleton } from './HomeCard'
import type { Run } from './HomePage'
import { itemKey } from './WidgetCard'

const builtIns = ['conversations', 'files', 'knowledge', 'boards', 'resume'] as const
const icons = {
  conversations: 'conversations',
  files: 'file',
  knowledge: 'knowledge',
  boards: 'boards',
  resume: 'clock',
} as const
const labels = {
  resume: 'home.resume.title',
  conversations: 'home.recentChats',
  files: 'home.recentFiles',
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

export function HomeShortcuts({ workspace, selected }: { workspace: number; selected: string[] }) {
  const t = useT()
  const shortcuts = (['knowledge', 'boards'] as const).filter((kind) => selected.includes(kind))
  if (!shortcuts.length) return null
  return (
    <nav className="ui-home-shortcuts" aria-label={t('home.shortcuts')}>
      {shortcuts.map((section) => (
        <ButtonLink key={section} icon={section} href={routePath({ workspace, section })}>
          {t(labels[section])}
        </ButtonLink>
      ))}
    </nav>
  )
}

export function HomePins({ workspace, pins }: { workspace: number; pins: HomeItem[] }) {
  const t = useT()
  const names = pins.map((pin) => pin.label || pin.app_name)
  const letters = initialsAmong(names)
  return (
    <HomeCard
      title={t('home.yourApps')}
      className="ui-home-pins"
      action={<HomeCardLink href={routePath({ workspace, section: 'apps' })}>{t('home.allApps')}</HomeCardLink>}
    >
      <ul className="ui-home-apps">
        {pins.map((pin, i) => (
          <li key={itemKey(pin)} className="ui-home-app">
            <AppAvatar name={names[i]} letters={letters[i]} icon={pin.app_icon} size="lg" decorative />
            <Link
              className="ui-home-app-name"
              href={appPath(workspace, pin.space_id, pin.app_id, pin.screen)}
              title={names[i]}
            >
              <bdi>{names[i]}</bdi>
            </Link>
          </li>
        ))}
      </ul>
    </HomeCard>
  )
}

const chatPath = (workspace: number, chat?: Conversation) =>
  routePath({ workspace, section: 'conversations', item: chat ? String(chat.id) : undefined })

export function useRecentChats(workspace: number): Loaded<Conversation[]> {
  return useLoad(
    () => api<RecentList>(`${ws(workspace)}/conversations/recent`).then((r) => r.conversations),
    [workspace],
  )
}

export function ContinueChat({ workspace, chat }: { workspace: number; chat: Conversation }) {
  const t = useT()
  const title = conversationTitle(chat)
  return (
    <ButtonLink className="ui-home-continue" href={chatPath(workspace, chat)} title={title}>
      {t('home.continue', { title })}
    </ButtonLink>
  )
}

export function RecentConversations({ workspace, recent }: { workspace: number; recent: Loaded<Conversation[]> }) {
  const t = useT()
  return (
    <HomeCard
      title={t('home.recentChats')}
      className="ui-home-recent"
      busy={recent.loading}
      action={<HomeCardLink href={chatPath(workspace)}>{t('home.viewAll')}</HomeCardLink>}
    >
      {recent.error && <Notice tone="danger">{recent.error}</Notice>}
      {recent.loading && !recent.data && <RowsSkeleton widths={['60%', '50%', '40%']} />}
      {recent.data?.length === 0 && <p className="ui-home-quiet">{t('conversations.none')}</p>}
      {Boolean(recent.data?.length) && (
        <Rows label={t('home.recentChats')}>
          {recent.data?.map((item) => (
            <Row
              key={item.id}
              href={chatPath(workspace, item)}
              title={<bdi>{conversationTitle(item)}</bdi>}
              status={item.updated_at && <ShortDate at={item.updated_at} />}
            />
          ))}
        </Rows>
      )}
    </HomeCard>
  )
}
