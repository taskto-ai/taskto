import { api, type Conversation, type Me, type Workspace, ws } from '../api'
import { builderPath, templatesPath } from '../apps/route'
import type { Key, Params } from '../i18n'
import { navigateWholeApp, routePath, type Section } from '../router'
import { type Area, areasFor, type Tab, tabsOf } from '../settings/areas'
import { SECTION_LABEL } from '../shell/nav'
import type { Theme } from '../theme'
import { fold } from './fold'

export type ActionContext = {
  workspace: number
  section: Section
  open: (path: string) => void
  close: () => void
  setTheme: (theme: Theme) => void
}

export type PaletteAction = {
  id: string
  label: Key
  keywords: Key
  params?: Params
  area?: Area
  run: (ctx: ActionContext) => void | Promise<void>
}

type Text = (key: Key, params?: Params) => string

const go = (section: Section) => (ctx: ActionContext) => {
  ctx.open(routePath({ workspace: ctx.workspace, section }))
}

const settings =
  (tab: string, section: Section = 'settings') =>
  (ctx: ActionContext) => {
    ctx.open(routePath({ workspace: ctx.workspace, section, item: tab }))
  }

const theme = (next: Theme) => (ctx: ActionContext) => {
  ctx.setTheme(next)
  ctx.close()
}

const ALIASES: Partial<Record<Tab, Key>> = {
  sessions: 'palette.keywords.settingsSessions',
  tokens: 'palette.keywords.settingsTokens',
  members: 'palette.keywords.settingsMembers',
  spaces: 'palette.keywords.settingsSpaces',
  providers: 'palette.keywords.providers',
  'cli-accounts': 'palette.keywords.cliAccounts',
  connections: 'palette.keywords.connections',
  password: 'palette.keywords.password',
  profile: 'palette.keywords.profile',
  notifications: 'palette.keywords.notifications',
  data: 'palette.keywords.data',
  email: 'palette.keywords.email',
}

const STATIC: PaletteAction[] = [
  { id: 'goHome', label: 'palette.actions.goHome', keywords: 'palette.keywords.goHome', run: go('home') },
  {
    id: 'goConversations',
    label: 'palette.actions.goConversations',
    keywords: 'palette.keywords.goConversations',
    run: go('conversations'),
  },
  {
    id: 'goKnowledge',
    label: 'palette.actions.goKnowledge',
    keywords: 'palette.keywords.goKnowledge',
    run: go('files'),
  },
  { id: 'goBoards', label: 'palette.actions.goBoards', keywords: 'palette.keywords.goBoards', run: go('boards') },
  { id: 'goApps', label: 'palette.actions.goApps', keywords: 'palette.keywords.goApps', run: go('apps') },
  { id: 'goInbox', label: 'palette.actions.goInbox', keywords: 'palette.keywords.goInbox', run: go('notifications') },
  {
    id: 'goSettings',
    label: 'palette.actions.goSettings',
    keywords: 'palette.keywords.goSettings',
    run: go('settings'),
  },
  {
    id: 'newConversation',
    label: 'palette.actions.newConversation',
    keywords: 'palette.keywords.newConversation',
    run: async (ctx) => {
      const created = await api<Conversation>(`${ws(ctx.workspace)}/conversations`, { method: 'POST', body: {} })
      ctx.open(routePath({ workspace: ctx.workspace, section: 'conversations', item: String(created.id) }))
    },
  },
  {
    id: 'buildApp',
    label: 'palette.actions.buildApp',
    keywords: 'palette.keywords.buildApp',
    run: (ctx) => ctx.open(builderPath(ctx.workspace)),
  },
  {
    id: 'browseTemplates',
    label: 'palette.actions.browseTemplates',
    keywords: 'palette.keywords.browseTemplates',
    run: (ctx) => ctx.open(templatesPath(ctx.workspace)),
  },
  {
    id: 'themeLight',
    label: 'palette.actions.themeLight',
    keywords: 'palette.keywords.themeLight',
    run: theme('light'),
  },
  { id: 'themeDark', label: 'palette.actions.themeDark', keywords: 'palette.keywords.themeDark', run: theme('dark') },
  {
    id: 'themeSystem',
    label: 'palette.actions.themeSystem',
    keywords: 'palette.keywords.themeSystem',
    run: theme('system'),
  },
]

export function paletteActions(me: Me, workspace: Workspace, section: Section): PaletteAction[] {
  const visible = STATIC
  const settingsActions: PaletteAction[] = areasFor(me, workspace).flatMap((area) =>
    tabsOf(area, me).map((tab) => ({
      id: `settings:${area}:${tab.tab}`,
      label: tab.label,
      keywords: ALIASES[tab.tab] ?? 'palette.keywords.settings',
      area,
      run: settings(tab.tab, area),
    })),
  )
  const switches = me.workspaces
    .filter((w) => w.id !== workspace.id)
    .map(
      (w): PaletteAction => ({
        id: `switchWorkspace-${w.id}`,
        label: 'palette.actions.switchWorkspace',
        keywords: 'palette.keywords.switchWorkspace',
        params: { name: w.name },
        run: (ctx) => {
          ctx.close()
          navigateWholeApp(routePath({ workspace: w.id, section }))
        },
      }),
    )
  const settingsAt = visible.findIndex((action) => action.id === 'themeLight')
  return [...visible.slice(0, settingsAt), ...switches, ...visible.slice(settingsAt), ...settingsActions]
}

export function actionMatches(action: PaletteAction, query: string, text: Text): boolean {
  const needle = fold(query.trim())
  if (!needle) return true
  const label = fold(text(action.label, action.params))
  const title = fold(actionTitle(action, text))
  const keywords = fold(text(action.keywords, action.params))
  return (
    label.includes(needle) ||
    title.includes(needle) ||
    keywords.includes(needle) ||
    (action.area ? fold(text(SECTION_LABEL[action.area])).includes(needle) : false)
  )
}

export function actionTitle(action: PaletteAction, text: Text): string {
  const label = text(action.label, action.params)
  return action.area ? text('palette.settingsAction', { tab: label, area: text(SECTION_LABEL[action.area]) }) : label
}
