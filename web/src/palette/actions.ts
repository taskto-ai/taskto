import { api, type Conversation, ws } from '../api'
import { builderPath, templatesPath } from '../apps/route'
import type { Key, Params } from '../i18n'
import { navigateWholeApp, routePath, type Section } from '../router'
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
  admin?: boolean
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
    run: go('knowledge'),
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
  {
    id: 'settingsProviders',
    label: 'settings.tabs.providers',
    keywords: 'palette.keywords.settingsProviders',
    run: settings('providers'),
  },
  {
    id: 'settingsCliAccounts',
    label: 'settings.tabs.cliAccounts',
    keywords: 'palette.keywords.settingsCliAccounts',
    run: settings('cli-accounts'),
  },
  {
    id: 'settingsConnections',
    label: 'settings.tabs.connections',
    keywords: 'palette.keywords.settingsConnections',
    run: settings('connections'),
  },
  {
    id: 'settingsTokens',
    label: 'palette.actions.settingsTokens',
    keywords: 'palette.keywords.settingsTokens',
    run: settings('tokens'),
  },
  {
    id: 'settingsSessions',
    label: 'palette.actions.settingsSessions',
    keywords: 'palette.keywords.settingsSessions',
    run: settings('sessions'),
  },
  {
    id: 'settingsMembers',
    label: 'palette.actions.settingsMembers',
    keywords: 'palette.keywords.settingsMembers',
    admin: true,
    run: settings('members', 'admin'),
  },
  {
    id: 'settingsSpaces',
    label: 'palette.actions.settingsSpaces',
    keywords: 'palette.keywords.settingsSpaces',
    admin: true,
    run: settings('spaces', 'admin'),
  },
]

export function paletteActions(
  role: 'admin' | 'member',
  workspaces: { id: number; name: string }[],
  workspace: number,
  section: Section,
): PaletteAction[] {
  const visible = STATIC.filter((action) => role === 'admin' || !action.admin)
  const switches = workspaces
    .filter((w) => w.id !== workspace)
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
  return [...visible.slice(0, settingsAt), ...switches, ...visible.slice(settingsAt)]
}

export function actionMatches(action: PaletteAction, query: string, text: Text): boolean {
  const needle = fold(query.trim())
  if (!needle) return true
  const label = fold(text(action.label, action.params))
  const keywords = fold(text(action.keywords, action.params))
  return label.includes(needle) || keywords.includes(needle)
}
