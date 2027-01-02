import { lazy, type ReactNode, Suspense } from 'react'
import type { Me, Workspace } from '../api'
import { WorkspaceAdmin } from '../apps/admin'
import { BoardsPage } from '../boards/BoardsPage'
import { BrowserPage } from '../browser/BrowserPage'
import { ConversationsPage, type DeskConversationNavigation } from '../conversations/ConversationsPage'
import { HomeDate, useGreeting } from '../home/greeting'
import { useT } from '../i18n'
import { KnowledgePage } from '../knowledge/KnowledgePage'
import { NotificationsPage } from '../notifications/NotificationsPage'
import type { Route } from '../router'
import { NoticeDue } from '../settings/AgentActivityNotice'
import { Page as PageFrame } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'

const AppsPage = lazy(() => import('../apps/AppsPage').then((m) => ({ default: m.AppsPage })))
const HomePage = lazy(() => import('../home/HomePage').then((m) => ({ default: m.HomePage })))
const SettingsPage = lazy(() => import('../settings/SettingsPage').then((m) => ({ default: m.SettingsPage })))

type SectionProps = {
  route: Route
  me: Me
  workspace: Workspace
  conversationNavigation?: DeskConversationNavigation
}

export function SectionPage(props: SectionProps) {
  return (
    <NoticeDue value={props.workspace.agent_activity_notice_due === true}>
      <Section {...props} />
    </NoticeDue>
  )
}

function Section({ route, me, workspace, conversationNavigation }: SectionProps): ReactNode {
  const t = useT()
  switch (route.section) {
    case 'home':
      return (
        <Suspense fallback={<HomeLoading name={me.user.name} />}>
          <HomePage
            key={`${me.user.id}:${route.workspace}`}
            workspace={route.workspace}
            user={me.user.id}
            name={me.user.name}
            admin={workspace.role === 'admin'}
          />
        </Suspense>
      )
    case 'conversations':
      if (route.item === 'browser') return <BrowserPage workspace={route.workspace} />
      return (
        <WorkspaceAdmin value={workspace.role === 'admin'}>
          <ConversationsPage workspace={route.workspace} open={route.item} deskNavigation={conversationNavigation} />
        </WorkspaceAdmin>
      )
    case 'knowledge':
      return (
        <KnowledgePage
          key={route.workspace}
          workspace={route.workspace}
          admin={workspace.role === 'admin'}
          open={route.item}
        />
      )
    case 'boards':
      return (
        <BoardsPage
          key={`${me.user.id}:${route.workspace}:${route.item ?? ''}`}
          workspace={route.workspace}
          user={me.user.id}
          open={route.item}
        />
      )
    case 'apps':
      return (
        <WorkspaceAdmin value={workspace.role === 'admin'}>
          <Suspense fallback={<Loading title={route.item ? undefined : t('shell.sections.apps')} />}>
            <AppsPage workspace={route.workspace} open={route.item} />
          </Suspense>
        </WorkspaceAdmin>
      )
    case 'files':
      return (
        <KnowledgePage
          key={route.workspace}
          workspace={route.workspace}
          admin={workspace.role === 'admin'}
          files={{ item: route.item }}
        />
      )
    case 'settings':
    case 'admin':
    case 'server':
      return (
        <Suspense fallback={<Loading />}>
          <SettingsPage me={me} workspace={workspace} area={route.section} tab={route.item} />
        </Suspense>
      )
    case 'notifications':
      return <NotificationsPage workspace={route.workspace} />
  }
}

function HomeLoading({ name }: { name: string }) {
  const t = useT()
  return (
    <PageFrame layout="collection" aria-busy="true">
      <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
      <PageHeader title={useGreeting(name)} titleText={t('shell.sections.home')} help={<HomeDate />} />
      <Skeleton shape="block" height="9rem" />
    </PageFrame>
  )
}

export function Loading({ title }: { title?: string }) {
  const t = useT()
  return (
    <PageFrame aria-busy="true">
      <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
      {title && <PageHeader title={title} />}
      <Skeleton width="40%" />
      <Skeleton shape="block" height="160px" />
      <Skeleton width="70%" />
    </PageFrame>
  )
}
