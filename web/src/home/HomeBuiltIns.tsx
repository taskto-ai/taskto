import { type Ref, useId, useState } from 'react'
import { api, type RecentConversations as RecentList, ws } from '../api'
import { conversationTitle } from '../conversations/title'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { routePath } from '../router'
import { Button, ButtonLink } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import type { Run } from './HomePage'

const builtIns = ['conversations', 'knowledge', 'boards'] as const
const labels = {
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
                leading={<Icon name={kind} />}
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

export function HomeBuiltIns({ workspace, selected }: { workspace: number; selected: string[] }) {
  const t = useT()
  const shortcuts = builtIns.filter((kind) => kind !== 'conversations' && selected.includes(kind))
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
      {selected.includes('conversations') && <RecentConversations workspace={workspace} />}
    </>
  )
}

function RecentConversations({ workspace }: { workspace: number }) {
  const t = useT()
  const id = useId()
  const path = (id?: number) =>
    routePath({ workspace, section: 'conversations', item: id === undefined ? undefined : String(id) })
  const recent = useLoad(
    () => api<RecentList>(`${ws(workspace)}/conversations/recent`).then((r) => r.conversations),
    [workspace],
  )
  return (
    <section className="ui-home-section" aria-labelledby={id} aria-busy={recent.loading || undefined}>
      <Heading level={2} id={id}>
        {t('home.recentChats')}
      </Heading>
      {recent.error && <Notice tone="danger">{recent.error}</Notice>}
      {recent.loading && !recent.data && <Skeleton width="40%" />}
      {recent.data?.length === 0 && <p className="ui-home-help">{t('conversations.none')}</p>}
      {Boolean(recent.data?.length) && (
        <Panel>
          <Rows label={t('home.recentChats')}>
            {recent.data?.map((item) => (
              <Row key={item.id} href={path(item.id)} title={conversationTitle(item)} />
            ))}
          </Rows>
        </Panel>
      )}
      <div>
        <ButtonLink size="sm" variant="ghost" href={path()}>
          {t('shell.sections.conversations')}
        </ButtonLink>
      </div>
    </section>
  )
}
