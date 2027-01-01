import { spawn } from 'node:child_process'
import { lstatSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { constants as osConstants, tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { parseArgs } from 'node:util'

const repo = fileURLToPath(new URL('../..', import.meta.url))

export const SIZES = [
  { name: 'desktop', width: 1440, height: 900 },
  { name: 'tablet', width: 820, height: 1100, touch: true },
  { name: 'phone', width: 390, height: 844, touch: true },
]
// Layout names correspond to the shell's sidebar, rail and drawer bands.
const RESPONSIVE_SIZES = [
  ...SIZES,
  { name: 'compact', width: 320, height: 568, touch: true, layout: 'phone' },
  { name: 'landscape', width: 844, height: 390, touch: true, layout: 'tablet' },
  { name: 'laptop', width: 1280, height: 720, layout: 'desktop' },
  { name: 'monitor', width: 1920, height: 1080, layout: 'desktop' },
  { name: 'wide', width: 2560, height: 1080, layout: 'desktop' },
  { name: 'ultrawide', width: 3440, height: 1440, layout: 'desktop' },
]
export const THEMES = ['light', 'dark']

const owner = {
  email: 'ana@example.com',
  name: 'Ana Ribeiro',
  password: 'sample-password-for-screens',
  workspace: 'Acme Studio',
}

const colleague = { name: 'Bruno Costa', password: 'sample-colleague-password-for-screens' }
const INBOX_CARD = 'Review the launch checklist'

const COMPONENTS_APP_NAME = 'Every component'
const C = (id, component, props = {}) => ({ id, component, ...props })
const label = (id, text) => C(id, 'Text', { text })
const COMPONENTS_APP = {
  screens: [
    {
      name: 'main',
      root: 'main-root',
      components: [
        C('main-root', 'Column', {
          children: ['title', 'intro', 'stats', 'chart', 'form-card', 'tabs', 'divider', 'list', 'more', 'actions'],
        }),
        C('title', 'Text', { text: 'Field visit', variant: 'h2' }),
        C('intro', 'Text', { text: 'Every control an app can draw, as the library draws it.', variant: 'caption' }),
        C('stats', 'Row', { children: ['stat-count', 'stat-total', 'stat-latest'] }),
        C('stat-count', 'Stat', { label: 'Visits', value: { path: '/count' } }),
        C('stat-total', 'Stat', { label: 'Hours logged', value: { path: '/total_hours' } }),
        C('stat-latest', 'Stat', { label: 'Status', value: 'On track' }),
        C('chart', 'Chart', {
          data: { path: '/hours_by_site' },
          variant: 'bar',
          label: 'Hours by site',
          unit: 'h',
        }),
        C('form-card', 'Card', { child: 'form' }),
        C('form', 'Column', {
          children: ['f-site', 'f-hours', 'f-notes', 'f-code', 'f-dates', 'f-kind', 'f-tools', 'f-urgent', 'f-effort'],
        }),
        C('f-site', 'TextField', {
          label: 'Site',
          value: { path: '/draft/site' },
          checks: [{ condition: { call: 'required', args: { value: { path: '/draft/site' } } }, message: 'Say where' }],
        }),
        C('f-hours', 'TextField', { label: 'Hours', variant: 'number', value: { path: '/draft/hours' } }),
        C('f-notes', 'TextField', { label: 'Notes', variant: 'longText', value: { path: '/draft/notes' } }),
        C('f-code', 'TextField', { label: 'Access code', variant: 'obscured', value: { path: '/draft/code' } }),
        C('f-dates', 'Row', { children: ['f-day', 'f-time'] }),
        C('f-day', 'DateTimeInput', { label: 'Day', enableDate: true, value: { path: '/draft/day' } }),
        C('f-time', 'DateTimeInput', { label: 'Start', enableTime: true, value: { path: '/draft/start' } }),
        C('f-kind', 'ChoicePicker', {
          label: 'Kind',
          variant: 'mutuallyExclusive',
          displayStyle: 'chips',
          options: [
            { label: 'Inspection', value: 'inspection' },
            { label: 'Repair', value: 'repair' },
            { label: 'Delivery', value: 'delivery' },
          ],
          value: { path: '/draft/kind' },
        }),
        C('f-tools', 'ChoicePicker', {
          label: 'Tools',
          variant: 'multipleSelection',
          displayStyle: 'checkbox',
          filterable: true,
          options: [
            { label: 'Ladder', value: 'ladder' },
            { label: 'Drill', value: 'drill' },
            { label: 'Meter', value: 'meter' },
          ],
          value: { path: '/draft/tools' },
        }),
        C('f-urgent', 'CheckBox', { label: 'Urgent', value: { path: '/draft/urgent' } }),
        C('f-effort', 'Slider', { label: 'Effort', min: 0, max: 10, value: { path: '/draft/effort' } }),
        C('tabs', 'Tabs', {
          tabs: [
            { title: 'Checklist', child: 'tab-checklist' },
            { title: 'History', child: 'tab-history' },
          ],
        }),
        C('tab-checklist', 'Text', { text: 'Check the meter, then the valves.' }),
        C('tab-history', 'Text', { text: 'No earlier visits.', variant: 'caption' }),
        C('divider', 'Divider'),
        C('list', 'List', { children: ['list-one', 'list-two'] }),
        C('list-one', 'Row', { align: 'center', children: ['list-icon', 'list-text'] }),
        C('list-icon', 'Icon', { name: { svgPath: 'M9 16.2 4.8 12l-1.4 1.4L9 19 21 7l-1.4-1.4z' } }),
        C('list-text', 'Text', { text: 'Meter read' }),
        C('list-two', 'Text', { text: 'Valves to check', variant: 'caption' }),
        C('more', 'Modal', { trigger: 'more-open', content: 'more-text' }),
        C('more-open', 'Button', { child: 'more-open-label', action: { event: { name: 'noop' } } }),
        label('more-open-label', 'Safety notes'),
        C('more-text', 'Text', { text: 'Wear gloves near the valves.' }),
        C('actions', 'Row', { children: ['a-help', 'a-clear', 'a-save'] }),
        C('a-help', 'Button', { variant: 'borderless', child: 'a-help-label', action: { event: { name: 'noop' } } }),
        label('a-help-label', 'Help'),
        C('a-clear', 'Button', { child: 'a-clear-label', action: { event: { name: 'noop' } } }),
        label('a-clear-label', 'Clear'),
        C('a-save', 'Button', {
          variant: 'primary',
          child: 'a-save-label',
          action: {
            event: { name: 'add', context: { site: { path: '/draft/site' }, hours: { path: '/draft/hours' } } },
          },
          checks: [{ condition: { call: 'required', args: { value: { path: '/draft/site' } } }, message: 'Say where' }],
        }),
        label('a-save-label', 'Submit'),
      ],
    },
  ],
  entry: 'main',
  collection: {
    fields: [
      { name: 'site', type: 'string', required: true },
      { name: 'hours', type: 'number' },
    ],
  },
  actions: {
    add: { kind: 'insert' },
    edit: { kind: 'update' },
    remove: { kind: 'delete' },
    noop: { kind: 'navigate', screen: 'main' },
  },
  summaries: { count: { kind: 'count' }, total_hours: { kind: 'sum', field: 'hours' } },
  series: { hours_by_site: { kind: 'sum', field: 'hours', group_by: 'site' } },
}

const CAPTURE_APP_NAME = 'Every capture field'
const CAPTURE_APP = {
  screens: [
    {
      name: 'main',
      root: 'main-root',
      components: [
        C('main-root', 'Column', { children: ['title', 'photos', 'place', 'signed', 'code', 'save'] }),
        C('title', 'Text', { text: 'Site visit', variant: 'h2' }),
        C('photos', 'PhotoInput', { field: 'photos', label: 'Photos of the site', value: { path: '/draft/photos' } }),
        C('place', 'LocationInput', { field: 'place', label: 'Where you are', value: { path: '/draft/place' } }),
        C('signed', 'SignatureInput', { field: 'signed', label: 'Your signature', value: { path: '/draft/signed' } }),
        C('code', 'BarcodeInput', { field: 'code', label: 'Asset tag', value: { path: '/draft/code' } }),
        C('save', 'Button', {
          variant: 'primary',
          child: 'save-label',
          action: {
            event: {
              name: 'add',
              context: {
                photos: { path: '/draft/photos' },
                place: { path: '/draft/place' },
                signed: { path: '/draft/signed' },
                code: { path: '/draft/code' },
              },
            },
          },
        }),
        label('save-label', 'Save the visit'),
      ],
    },
  ],
  entry: 'main',
  collection: {
    fields: [
      { name: 'photos', type: 'attachment', max_files: 3 },
      { name: 'place', type: 'location' },
      { name: 'signed', type: 'signature' },
      { name: 'code', type: 'barcode' },
    ],
  },
  actions: { add: { kind: 'insert' } },
}

export const PHASES = ['first-run', 'empty', 'member', 'member-pt', 'seeded', 'signed-out']

const heading = (s, name) => s.page.getByRole('heading', { name, exact: true })
const greeting = (s) => s.page.locator('.ui-home').getByRole('heading', { level: 1 }).first()
const column = (s, name) => s.page.getByRole('heading', { name: new RegExp(`^${name} \\d+$`) })
const text = (s, value, exact = false) => s.page.getByText(value, { exact })

function healthStatuses(s, state) {
  const update = {
    'up-to-date': /^No update found at the last check, /,
    available: 'Update available:',
    failed: 'The last update run failed',
    'backup-stalled': 'A scheduled backup was missed',
  }[state]
  return [
    text(s, update),
    state === 'backup-stalled' ? text(s, 'The backup report is out of date') : text(s, 'Backup succeeded', true),
  ]
}

async function openAbout(s) {
  const toggle = s.page.getByRole('button', { name: 'About this app' })
  await toggle.waitFor()
  for (let tries = 0; tries < 4 && (await toggle.getAttribute('aria-expanded')) !== 'true'; tries++)
    await toggle.click()
}
const sectionsLink = (s, name) => s.page.getByRole('navigation', { name: 'Sections' }).getByRole('link', { name })

async function openDrawerFor(s, target) {
  const drawer = s.page.getByRole('button', { name: 'Open the menu' })
  await drawer.or(target).first().waitFor()
  if (await drawer.isVisible()) await drawer.click()
}

async function saveDeskTabs(s, sections) {
  await s.page.goto('about:blank')
  const workspace = s.ids.workspace
  const desks = `/api/workspaces/${workspace}/desks/main`
  const tabs = sections.map((section, i) => ({ id: `t${i}`, path: `/w/${workspace}/${section}` }))
  const layout = { v: 1, focus: 'g', root: { group: 'g', active: 't0', tabs } }
  for (let attempt = 0; attempt < 10; attempt++) {
    const desk = await (await s.page.request.get(desks)).json()
    const saved = await s.page.request.put(`${desks}/layout`, { data: { version: desk.version, layout } })
    if (saved.ok()) return
    if (saved.status() !== 409) throw new Error(`the desk was not saved: ${saved.status()}`)
    await new Promise((resolve) => setTimeout(resolve, 200))
  }
  throw new Error('the desk kept changing under the capture')
}

export const SETTINGS_HEADINGS = {
  'settings/profile': 'Profile',
  'settings/password': 'Security',
  'settings/sessions': 'Sessions',
  'settings/tokens': 'Access tokens',
  'settings/data': 'Your data and account',
  'settings/notifications': 'Notification settings',
  'settings/chat-defaults': 'Chat defaults',
  'settings/memory': 'Memory',
  'settings/providers': 'Your AI services',
  'settings/cli-accounts': 'Your coding agents',
  'settings/keys': 'Personal keys',
  'settings/connections': 'Cloud files',
  'settings/skills': 'Your skills',
  'settings/agent-profiles': 'Agents',
  'settings/search': 'Your search',
  'settings/dictation': 'Your dictation',
  'settings/budgets': 'Your spending limit',
  'settings/agent-activity': 'Your agent activity',
  'settings/storage': 'Your storage',
  'settings/install': 'Install the app',
  'settings/about': 'About',
  'admin/general': 'General',
  'admin/members': 'Members',
  'admin/spaces': 'Team spaces',
  'admin/audit': 'Audit log',
  'admin/legal-holds': 'Legal holds',
  'admin/routines': 'Routines',
  'admin/export': 'Workspace export',
  'admin/starter-packs': 'Starter packs',
  'admin/providers': 'This workspace’s AI services',
  'admin/cli-accounts': 'This workspace’s coding agents',
  'admin/skills': 'This workspace’s skills',
  'admin/agent-profiles': 'Agents',
  'admin/search': 'This workspace’s search',
  'admin/dictation': 'This workspace’s dictation',
  'admin/voice': 'Spoken replies',
  'admin/prices': 'Model prices',
  'admin/budgets': 'This workspace’s spending limits',
  'admin/storage': 'This workspace’s storage',
  'admin/agent-policy': 'Agent policy',
  'admin/agent-activity': 'Agent activity',
  'admin/adoption': 'Adoption',
  'admin/integrations': 'Outside services',
  'admin/integration-approvals': 'App requests',
  'admin/integration-events': 'Service activity',
  'server/status': 'Server health',
  'server/capacity': 'Capacity',
  'server/workspaces': 'Workspaces',
  'server/organization': 'Organization',
  'server/email': 'Address and email',
  'server/signin': 'Accounts and sign-in',
  'server/retention': 'Storage and retention',
  'server/network': 'Network access',
  'server/agents': 'AI and voice',
  'server/speech': 'Voice',
  'server/setup': 'Installation',
}
export const SETTINGS_TABS = Object.keys(SETTINGS_HEADINGS)

const computerFixture = {
  id: 1,
  name: 'Studio laptop',
  os: 'macOS',
  version: '1.4.0',
  address: '192.0.2.7',
  phrase: '',
  created_at: '2026-12-09T00:16:00Z',
  confirmed: true,
  workspaces: [1],
  online: true,
  last_seen_at: '2026-12-09T00:20:00Z',
  last_address: '192.0.2.7',
}

const activityFixture = {
  state: 'reported',
  report: {
    paused: true,
    app: true,
    version: '1.4.0',
    running: [
      { kind: 'turn', name: 'claude', since: '2026-12-09T00:18:00Z' },
      { kind: 'browser', name: 'personal', since: null },
    ],
  },
}

async function showComputers(s, paired = false) {
  await s.page.route('**/api/me', async (route) => {
    const response = await route.fetch()
    const body = await response.json()
    body.computers = true
    await route.fulfill({ response, json: body })
  })
  await s.page.route('**/api/me/nodes', (route) =>
    route.fulfill({ json: { nodes: paired ? [computerFixture] : [], workspaces_off: [] } }),
  )
  await s.page.route('**/api/me/nodes/*/activity', (route) => route.fulfill({ json: activityFixture }))
  await s.go(s.path('settings', 'computers'))
}

const SAMPLE_REPLY = [
  'The launch plan is ready for review.',
  '| Step | Owner | Days |\n| --- | --- | --- |\n| Write the page | Ana | 3 |\n| Check the links | Bo | 1 |',
  '```ts\n// Days left before the launch\nconst daysLeft = (due: Date) => Math.ceil((+due - Date.now()) / 86_400_000)\n```',
  '> [!NOTE]\n> The page goes live at 09:00.',
].join('\n\n')

export const SCREENS = [
  ...['hosted', 'local', 'preset'].map((kind) => ({
    name: `provider-form-${kind}`,
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('settings', 'providers'))
      await s.page
        .getByRole('region', { name: 'Your own AI services' })
        .getByRole('button', { name: 'Add an AI service' })
        .click()
      const dialog = s.page.getByRole('dialog')
      if (kind === 'preset') await dialog.getByRole('button', { name: 'Use OpenCode Go' }).click()
      else {
        await dialog.getByLabel('Name', { exact: true }).fill(kind === 'hosted' ? 'Example AI' : 'Local models')
        await dialog
          .getByLabel('Address of the AI service')
          .fill(kind === 'hosted' ? 'https://api.example.com/v1' : 'http://localhost:11434/v1')
        await dialog.getByLabel('Models', { exact: true }).fill(kind === 'hosted' ? 'example-model' : 'llama3.1:8b')
      }
      await dialog.locator('.ui-dialog-body').evaluate((body) => {
        body.scrollTop = 0
      })
    },
    ready: (s) => [s.page.getByRole('dialog'), s.page.getByLabel('Address of the AI service')],
  })),
  ...[
    ['integration-switch-off', 'Switch off', 'Switch off Sample shop?'],
    ['integration-remove', 'Remove', 'Remove Sample shop?'],
    ['integration-spaces', 'Where it can be used', 'Spaces of Sample shop'],
  ].map(([name, action, title]) => ({
    name,
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('admin', 'integrations'))
      await s.page.getByRole('button', { name: 'More actions for Sample shop' }).click()
      await s.page.getByRole('menuitem', { name: action, exact: true }).click()
    },
    ready: (s) => s.page.getByRole(name === 'integration-spaces' ? 'dialog' : 'alertdialog', { name: title }),
  })),
  {
    name: 'setup',
    phase: 'first-run',
    show: (s) => s.go('/'),
    ready: (s) => [
      heading(s, 'Set up this server'),
      s.page.getByRole('button', { name: 'Create account and workspace' }),
    ],
  },
  {
    name: 'login',
    phase: 'signed-out',
    show: (s) => s.go('/'),
    ready: (s) => [heading(s, 'Sign in'), s.page.getByRole('button', { name: 'Sign in', exact: true })],
  },
  {
    name: 'public-page',
    phase: 'signed-out',
    show: async (s) => {
      await s.page.route('**/api/public/p/*', (route) =>
        route.fulfill({
          json: {
            kind: 'document',
            title: 'Launch plan',
            content:
              '# Launch plan\n\nShip the beta in two weeks.\n\n## Steps\n\n1. Finish onboarding\n2. Write the launch post\n3. Record the demo\n',
            updated_at: '2026-12-10T10:00:00Z',
          },
        }),
      )
      await s.go('/p/screens-public-page')
    },
    ready: (s) => [heading(s, 'Launch plan'), heading(s, 'Steps'), text(s, 'Published with taskto.ai')],
  },
  {
    name: 'public-page-password',
    phase: 'signed-out',
    show: async (s) => {
      await s.page.route('**/api/public/p/*', (route) =>
        route.fulfill({ status: 401, json: { error: 'password required', code: 'publication_password_required' } }),
      )
      await s.go('/p/screens-public-password')
    },
    ready: (s) => [heading(s, 'This page is protected'), s.page.getByLabel('Password', { exact: true })],
  },
  {
    name: 'empty-home',
    phase: 'empty',
    show: (s) => s.go(s.path('home')),
    ready: (s) => [greeting(s), s.page.getByRole('button', { name: 'Add to Home', exact: true })],
  },
  {
    name: 'member-first-home',
    phase: 'member',
    show: (s) => s.go(s.path('home')),
    ready: (s) => [greeting(s), text(s, 'Start with Files & Docs')],
  },
  {
    name: 'member-empty-conversations',
    phase: 'member',
    show: (s) => s.go(s.path('conversations')),
    ready: (s) => [heading(s, 'Conversations'), heading(s, 'Ask the agent')],
  },
  {
    name: 'member-first-home-pt',
    phase: 'member-pt',
    show: (s) => s.go(s.path('home')),
    ready: (s) => [greeting(s), text(s, 'Comece pela Arquivos e documentos')],
  },
  {
    name: 'empty-apps-pt',
    phase: 'member-pt',
    show: (s) => s.go(s.path('apps')),
    ready: (s) => [heading(s, 'Apps'), text(s, 'Você ainda não tem apps', true)],
  },
  {
    name: 'empty-conversations',
    phase: 'empty',
    show: (s) => s.go(s.path('conversations')),
    ready: (s) => [heading(s, 'Conversations'), heading(s, 'Ask the agent')],
  },
  {
    name: 'empty-knowledge',
    phase: 'empty',
    show: (s) => s.go(s.path('knowledge')),
    ready: (s) => [heading(s, 'Files & Docs'), text(s, 'Nothing in Files & Docs yet.')],
  },
  {
    name: 'empty-boards',
    phase: 'empty',
    show: (s) => s.go(s.path('boards')),
    ready: (s) => [heading(s, 'Personal'), column(s, 'Backlog')],
  },
  {
    name: 'empty-apps',
    phase: 'empty',
    show: (s) => s.go(s.path('apps')),
    ready: (s) => [heading(s, 'Apps'), text(s, 'No apps yet', true)],
  },
  {
    name: 'empty-inbox',
    phase: 'empty',
    show: (s) => s.go(s.path('inbox')),
    ready: (s) => [heading(s, 'Notifications'), text(s, 'No notifications yet.')],
  },
  {
    name: 'home',
    phase: 'seeded',
    show: (s) => s.go(s.path('home')),
    ready: (s) => [greeting(s), text(s, `From ${s.ids.homeApp}`)],
  },
  {
    name: 'home-customise',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('home'))
      await s.page.getByRole('button', { name: 'Customize' }).first().click()
    },
    ready: (s) => [s.page.getByRole('button', { name: 'Done', exact: true }), heading(s, 'Add from your apps')],
  },
  {
    name: 'conversations',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations')),
    ready: (s) => [heading(s, 'Conversations'), s.page.getByRole('link', { name: /Plan the launch week/ }).first()],
  },
  {
    name: 'conversation',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations', s.ids.conversation)),
    ready: (s) => [
      heading(s, 'Plan the launch week'),
      text(s, 'List files in Files & Docs').first(),
      text(s, 'The launch plan is ready for review.'),
    ],
  },
  {
    name: 'conversation-share',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('conversations', s.ids.conversation))
      await s.page.getByRole('button', { name: 'Share', exact: true }).click()
    },
    ready: (s) => [s.page.getByRole('dialog', { name: 'Share this conversation' }), s.page.getByLabel('Add a person')],
  },
  {
    name: 'conversation-new',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations', 999999)),
    ready: (s) => [heading(s, 'Plan the launch week'), text(s, 'Add a card to a board')],
  },
  {
    name: 'conversation-failed',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('conversations', 999999))
      await s.page.locator('.ui-chat-failed-more > summary').click()
    },
    ready: (s) => [text(s, 'The model said: rate limit reached'), s.page.getByLabel('Answer with another model…')],
  },
  {
    name: 'conversation-archived',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations', 999999)),
    ready: (s) => [s.page.getByRole('button', { name: 'Unarchive', exact: true })],
  },
  {
    name: 'conversation-gone',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations', 999999)),
    ready: (s) => [
      text(s, 'You can’t open this conversation any more'),
      s.page.getByRole('link', { name: 'Back to conversations' }),
    ],
  },
  {
    name: 'conversation-reconnecting',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations', 999999)),
    ready: (s) => [text(s, 'Nothing is lost')],
  },
  {
    name: 'library-sidebar',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('files'))
      await openDrawerFor(s, sectionsLink(s, 'Files & Docs'))
    },
    ready: (s) => [sectionsLink(s, 'Files & Docs')],
  },
  {
    name: 'library',
    phase: 'seeded',
    show: (s) => s.go(s.path('knowledge')),
    ready: (s) => [heading(s, 'Files & Docs'), text(s, 'welcome.md', true)],
  },
  {
    name: 'library-drop-over',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('knowledge'))
      await text(s, 'welcome.md', true).waitFor()
      await s.page.evaluate(() => {
        const files = new DataTransfer()
        files.items.add(new File(['x'], 'plan.pdf'))
        document
          .querySelector('.kb')
          ?.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: files }))
      })
    },
    ready: (s) => [heading(s, 'Files & Docs'), s.page.locator('.kb[data-dropping]')],
  },
  {
    name: 'my-files',
    phase: 'seeded',
    show: (s) => s.go(s.path('files')),
    ready: (s) => [heading(s, 'My files')],
  },
  {
    name: 'my-files-upload',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('files'))
      await s.page.getByRole('button', { name: 'Upload', exact: true }).first().click()
    },
    ready: (s) => [
      s.page.getByRole('dialog', { name: 'Upload' }),
      s.page.getByRole('button', { name: /Choose files/ }),
    ],
  },
  {
    name: 'knowledge-upload',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('knowledge'))
      await s.page
        .getByRole('button', { name: /^Create or upload in/ })
        .first()
        .click()
      await s.page.getByRole('menuitem', { name: 'Upload' }).click()
    },
    ready: (s) => [
      s.page.getByRole('dialog', { name: 'Upload a file' }),
      s.page.getByRole('button', { name: /Choose a file/ }),
    ],
  },
  {
    name: 'team-space',
    phase: 'seeded',
    show: (s) => s.go(s.path('knowledge', `${s.ids.team}`)),
    ready: (s) => [heading(s, 'Product team')],
  },
  ...['up-to-date', 'available', 'failed', 'backup-stalled'].map((state) => ({
    name: `server-status-${state}`,
    phase: 'seeded',
    show: (s) => s.go(s.path('server', 'status')),
    ready: (s) => [heading(s, 'Server health'), ...healthStatuses(s, state)],
    beforeCapture: async (s) => {
      for (const status of healthStatuses(s, state)) {
        await status.evaluate((el) => {
          const panel = el.closest('summary, .ui-notice') ?? el
          panel.scrollIntoView({ block: 'nearest', behavior: 'instant' })
        })
      }
    },
  })),
  {
    name: 'server-capacity-low-space',
    phase: 'seeded',
    show: async (s) => {
      await s.page.route('**/api/workspaces/*/capacity', async (route) => {
        const response = await route.fetch()
        const body = await response.json()
        const measured = (bytes) => ({ state: 'measured', bytes, count: null, measured_at: '2026-12-10T08:30:00Z' })
        body.filesystem = {
          total: measured(500e9),
          used: measured(460e9),
          free: measured(40e9),
          available: measured(32e9),
          low_space: true,
        }
        await route.fulfill({ response, json: body })
      })
      await s.go(s.path('server', 'capacity'))
    },
    ready: (s) => [heading(s, 'Capacity'), text(s, 'Low disk space')],
  },
  ...[50, 92, 100].map((percent) => ({
    name: `admin-storage-at-${percent}`,
    phase: 'seeded',
    show: async (s) => {
      await s.page.route('**/api/workspaces/*/usage', async (route) => {
        const response = await route.fetch()
        const body = await response.json()
        body.quota.workspace = 10e9
        body.total = (10e9 * percent) / 100
        await route.fulfill({ response, json: body })
      })
      await s.go(s.path('admin', 'storage'))
    },
    ready: (s) => [heading(s, SETTINGS_HEADINGS['admin/storage'])],
  })),
  {
    name: 'server-capacity-host-report-stale',
    phase: 'seeded',
    show: async (s) => {
      await s.page.route('**/api/workspaces/*/capacity', async (route) => {
        const response = await route.fetch()
        const body = await response.json()
        const at = '2026-12-10T08:20:00Z'
        const old = (bytes, count) => ({ state: 'stale', bytes, count, measured_at: at })
        body.host = {
          report: { state: 'stale', collected_at: at },
          update_archives: old(1234567890, 3),
          unfinished_archives: old(0, 0),
          archive_filesystem: { total: old(107374182400, null), available: old(8e9, null), low_space: false },
          images: old(4186000000, null),
          backup_host: { state: 'not_measured', bytes: null, count: null, measured_at: null },
        }
        await route.fulfill({ response, json: body })
      })
      await s.go(s.path('server', 'capacity'))
    },
    ready: (s) => [heading(s, 'Capacity'), text(s, 'The host report is old')],
  },
  ...[
    ['server-capacity-load', 'Load'],
    ['server-capacity-recovery', 'Chats'],
  ].map(([name, from]) => ({
    name,
    phase: 'seeded',
    show: async (s) => {
      await s.page.route('**/api/workspaces/*/capacity/load', async (route) => {
        const now = new Date()
        const classes = (success, serverError = 0) => ({
          informational: 0,
          success,
          redirect: 0,
          client_error: 0,
          server_error: serverError,
        })
        const latency = (counts) =>
          [5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, null].map((up_to_millis, i) => ({
            up_to_millis,
            count: counts[i] ?? 0,
          }))
        const queue = (pending, overdue, oldest) => ({
          pending,
          running: 0,
          overdue,
          oldest_due_seconds: oldest,
          truncated: false,
        })
        await route.fulfill({
          json: {
            since: new Date(now.getTime() - 6 * 3600e3).toISOString(),
            now: now.toISOString(),
            in_flight: 4,
            requests: 18240,
            classes: classes(18200, 3),
            routes: [
              {
                route: 'GET /api/me',
                requests: 9000,
                classes: classes(9000),
                total_millis: 27000,
                latency_millis: latency([6000, 2500, 400, 100]),
              },
              {
                route: 'GET /api/workspaces/{workspace}/boards',
                requests: 5240,
                classes: classes(5237, 3),
                total_millis: 262000,
                latency_millis: latency([1000, 1500, 1500, 800, 300, 100, 40]),
              },
              {
                route: 'POST /api/workspaces/{workspace}/conversations',
                requests: 4000,
                classes: classes(4000),
                total_millis: 1200000,
                latency_millis: latency([0, 0, 0, 200, 800, 1500, 1000, 400, 100]),
              },
              {
                route: 'csrf',
                requests: 12,
                classes: { informational: 0, success: 0, redirect: 0, client_error: 12, server_error: 0 },
                total_millis: 24,
                latency_millis: latency([12]),
              },
              {
                route: 'unmatched',
                requests: 30,
                classes: { informational: 0, success: 0, redirect: 0, client_error: 30, server_error: 0 },
                total_millis: 60,
                latency_millis: latency([30]),
              },
            ],
            sqlite: { busy_returns: 2 },
            gauges: {
              queues: {
                jobs: [
                  { kind: 'card.due-reminder', pending: 12, running: 1, overdue: 4, oldest_due_seconds: 95 },
                  { kind: 'directory.sync', pending: 1, running: 0, overdue: 0, oldest_due_seconds: 0 },
                ],
                jobs_truncated: false,
                app_effects: queue(5, 0, 0),
                integration_events: queue(7, 2, 600),
                integration_messages: queue(0, 0, 0),
              },
              turns: { running: 3, queued: 1 },
              cli_turns: null,
              streams: { open: 9, topics: 4, refused: 6, max_per_person: 16 },
              browsers: null,
              backup: {
                health: 'ok',
                interval_seconds: 86400,
                retry_window_seconds: 7200,
                last_success_age_seconds: 21600,
                due_in_seconds: 68400,
                last_duration_seconds: 90.5,
                last_bytes: 5242880,
                last_added_bytes: 1048576,
                worst_case_loss_seconds: 90090,
              },
              host: { samples: [] },
            },
          },
        })
      })
      await s.go(s.path('server', 'capacity'))
    },
    ready: (s) => [heading(s, 'Capacity'), heading(s, 'Recovery'), text(s, 'Worst-case loss window')],
    beforeCapture: (s) => heading(s, from).evaluate((el) => el.scrollIntoView({ block: 'start', behavior: 'instant' })),
  })),
  {
    name: 'knowledge',
    phase: 'seeded',
    show: (s) => s.go(s.path('knowledge')),
    ready: (s) => [heading(s, 'Files & Docs'), text(s, 'welcome.md', true)],
  },
  {
    name: 'knowledge-document',
    phase: 'seeded',
    show: (s) => s.go(s.path('knowledge', `${s.ids.space}:welcome.md`)),
    ready: (s) => [heading(s, 'Welcome'), heading(s, 'Getting started')],
  },
  ...[
    ['document-share-private', 'space', 'welcome.md'],
    ['document-share-shared', 'team', 'handbook.md'],
  ].map(([name, space, path]) => ({
    name,
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('knowledge', `${s.ids[space]}:${path}`))
      await s.page.getByRole('button', { name: 'Share', exact: true }).first().click()
    },
    ready: (s) => [
      s.page.getByRole('dialog', { name: 'Share' }),
      s.page.getByLabel('Document link'),
      ...(space === 'team' ? [s.page.getByRole('list', { name: 'Space members' })] : []),
    ],
  })),
  ...['team', 'public', 'password'].map((access) => ({
    name: `document-publish-${access}`,
    phase: 'seeded',
    show: async (s) => {
      const me = await (await s.page.request.get('/api/me')).json()
      const publication = {
        id: 7,
        space_id: s.ids.space,
        kind: 'document',
        subject: 'welcome.md',
        title: 'Welcome',
        access,
        token_hint: 'abcd',
        created_by: me.user.id,
        created_by_name: me.user.name,
        created_at: '2026-12-10T10:00:00Z',
        updated_at: '2026-12-10T10:00:00Z',
        views: 12,
        ended: false,
      }
      await s.page.route('**/spaces/*/publications', (route) =>
        route.fulfill({ json: { enabled: true, available: true, publications: [publication] } }),
      )
      await s.page.route('**/spaces/*/publications/7', (route) =>
        route.fulfill({ json: { publication, url: 'https://docs.example.test/p/sample-link-value' } }),
      )
      await s.go(s.path('knowledge', `${s.ids.space}:welcome.md`))
      await s.page.getByRole('button', { name: 'Share', exact: true }).first().click()
      await s.page.getByRole('dialog', { name: 'Share' }).getByRole('button', { name: 'Publish to a link' }).click()
    },
    ready: (s) => [
      s.page.getByRole('dialog', { name: 'Publish to a link' }),
      s.page.getByLabel('Link to the published page'),
    ],
  })),
  {
    name: 'whiteboard',
    phase: 'seeded',
    show: (s) => s.go(s.path('knowledge', `${s.ids.space}:Launch planning.whiteboard.json`)),
    ready: (s) => [
      s.page.getByRole('region', { name: /Launch planning/ }),
      s.page.locator('.excalidraw canvas.interactive'),
    ],
  },
  {
    name: 'knowledge-editor',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('knowledge', `${s.ids.space}:welcome.md`))
      await s.page.getByRole('button', { name: 'Edit', exact: true }).first().click()
    },
    ready: (s) => [
      s.page.getByRole('textbox', { name: 'Text' }),
      s.page.getByRole('button', { name: 'Save', exact: true }),
    ],
  },
  {
    name: 'knowledge-deleted',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('knowledge'))
      await s.page.getByRole('button', { name: /^More actions for/ }).click()
      await s.page.getByRole('menuitem', { name: 'Deleted documents' }).click()
    },
    ready: (s) => [s.page.getByRole('dialog', { name: 'Deleted documents' }), text(s, 'retired-notes.md', true)],
  },
  {
    name: 'knowledge-search',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('knowledge'))
      const box = s.page.getByRole('searchbox').first()
      await box.fill('launch')
      await box.press('Enter')
    },
    ready: (s) => [
      heading(s, 'Results for “launch”'),
      s.page.getByRole('region', { name: 'Search results' }).getByText('Launch plan', { exact: true }),
    ],
  },
  {
    name: 'palette-whiteboard',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('knowledge'))
      await text(s, 'welcome.md', true).waitFor()
      await s.page.keyboard.press('ControlOrMeta+k')
      await s.page.getByRole('combobox', { name: 'Search' }).fill('launch')
    },
    ready: (s) => [s.page.getByRole('option', { name: /Launch planning/ }).first()],
  },
  {
    name: 'knowledge-search-focus',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('knowledge'))
      await s.page.getByRole('searchbox').first().focus()
    },
    ready: (s) => [text(s, 'Search all spaces'), text(s, 'welcome.md', true)],
  },
  {
    name: 'knowledge-hide-menu',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('knowledge'))
      await s.page.getByRole('button', { name: 'Actions for welcome.md' }).click()
    },
    ready: (s) => [text(s, 'Hide from agents'), text(s, 'Hidden items have a lock')],
  },
  {
    name: 'boards',
    phase: 'seeded',
    show: (s) => s.go(s.path('boards')),
    ready: (s) => [heading(s, 'Personal'), text(s, 'Write the launch post')],
  },
  {
    name: 'board',
    phase: 'seeded',
    show: (s) => s.go(s.path('boards', `${s.ids.space}:${s.ids.board}`)),
    ready: (s) => [column(s, 'Backlog'), text(s, 'Dark mode contrast pass'), text(s, 'Audit log filters')],
  },
  {
    name: 'board-drop-cue',
    phase: 'seeded',
    only: 'desktop',
    show: async (s) => {
      await s.go(s.path('boards', `${s.ids.space}:${s.ids.board}`))
      const page = s.page
      const grabbed = await page.getByRole('button', { name: /^Record the demo video/ }).boundingBox()
      const first = await page.getByRole('button', { name: /^Fix the onboarding checklist copy/ }).boundingBox()
      await page.mouse.move(grabbed.x + grabbed.width / 2, grabbed.y + grabbed.height / 2)
      await page.mouse.down()
      await page.mouse.move(first.x + first.width / 2, first.y + first.height / 2, { steps: 12 })
      await page.mouse.move(first.x + first.width / 2, first.y + first.height - 6, { steps: 4 })
      await page.mouse.move(first.x + first.width / 2 + 1, first.y + first.height - 5)
      await page.locator('.ui-board-card[data-landing="before"]', { hasText: 'Review the pricing page' }).waitFor()
    },
    cleanup: async (s) => {
      await s.page.keyboard.press('Escape')
      await s.page.mouse.up()
    },
    ready: (s) => [s.page.locator('.ui-board-card[data-landing]')],
  },
  {
    name: 'board-shared',
    phase: 'seeded',
    show: (s) => s.go(s.path('boards', `${s.ids.team}:${s.ids.teamBoard}`)),
    ready: (s) => [column(s, 'Backlog'), text(s, 'Quotas: design the usage view'), heading(s, 'Launch')],
  },
  {
    name: 'card-open',
    phase: 'seeded',
    show: (s) => s.go(s.path('boards', `${s.ids.space}:${s.ids.board}:${s.ids.card}`)),
    ready: (s) => [heading(s, 'Write the launch post'), text(s, 'Looks good. Can we add the pricing table?')],
  },
  {
    name: 'board-archived',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('boards', `${s.ids.space}:${s.ids.board}`))
      await s.page.getByRole('button', { name: 'Board actions' }).click()
      await s.page.getByRole('menuitem', { name: 'Archived cards' }).click()
    },
    ready: (s) => [
      s.page.getByRole('region', { name: 'Archived cards' }),
      s.page.getByRole('button', { name: 'Back to the board' }),
    ],
  },
  {
    name: 'board-filter',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('boards', `${s.ids.space}:${s.ids.board}`))
      await s.page.getByRole('button', { name: /^Filter the cards/ }).click()
    },
    ready: (s) => [s.page.getByRole('menuitemcheckbox', { name: 'Overdue only' })],
  },
  {
    name: 'card-blocked',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('boards', `${s.ids.space}:${s.ids.board}`))
      await s.page.getByRole('button', { name: /^Audit log filters/ }).click()
    },
    ready: (s) => [heading(s, 'Audit log filters'), text(s, 'Blocked: waiting for the audit log API')],
  },
  {
    name: 'card-blocked-form',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('boards', `${s.ids.space}:${s.ids.board}:${s.ids.card}`))
      await s.page.getByRole('button', { name: 'Mark as blocked' }).click()
    },
    ready: (s) => [s.page.getByRole('form', { name: 'Mark as blocked' }), text(s, 'Enter a reason or choose a card.')],
  },
  {
    name: 'card-link-document',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('boards', `${s.ids.space}:${s.ids.board}:${s.ids.card}`))
      await s.page.getByRole('button', { name: 'Link a document', exact: true }).click()
    },
    ready: (s) => [s.page.getByRole('group', { name: 'Link a document' }), text(s, /^\d+ documents?$/)],
  },
  {
    name: 'card-move',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('boards', `${s.ids.space}:${s.ids.board}`))
      await s.page.getByRole('button', { name: 'Move “Write the launch post”' }).click()
    },
    ready: (s) => [s.page.getByRole('menuitem', { name: 'To the “Doing” column' })],
  },
  {
    name: 'card-add',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('boards', `${s.ids.space}:${s.ids.board}`))
      await s.page.getByRole('button', { name: 'Add a card' }).first().click()
    },
    ready: (s) => [s.page.getByRole('form', { name: /^New card in/ }), text(s, 'Write the launch post')],
  },
  {
    name: 'apps',
    phase: 'seeded',
    show: (s) => s.go(s.path('apps')),
    ready: (s) => [heading(s, 'Apps'), s.page.getByRole('main').getByText(s.ids.appName)],
  },
  {
    name: 'apps-templates',
    phase: 'seeded',
    show: (s) => s.go(s.path('apps', 'templates')),
    ready: (s) => [
      heading(s, 'Start from a template'),
      s.page.getByRole('button', { name: 'Use this template: Expense tracker', exact: true }),
    ],
  },
  {
    name: 'app-open',
    phase: 'seeded',
    show: (s) => s.go(s.path('apps', `${s.ids.space}-${s.ids.app}`)),
    ready: (s) => heading(s, s.ids.appName),
  },
  ...['personal', 'shared'].map((kind) => ({
    name: `app-builder-${kind}`,
    phase: 'seeded',
    needsAgent: true,
    show: async (s) => {
      const space = kind === 'personal' ? s.ids.space : s.ids.team
      const app = kind === 'personal' ? s.ids.draft : s.ids.sharedDraft
      const appCreatedAt = kind === 'personal' ? s.ids.draftCreatedAt : s.ids.sharedDraftCreatedAt
      await s.go(s.path('apps'))
      await s.page.waitForFunction((user) => localStorage.getItem('taskto:drafts-of') === String(user), s.ids.owner)
      await s.page.evaluate(
        ({ user, workspace, conversation, space, app, appCreatedAt, conversationCreatedAt }) => {
          localStorage.setItem(
            `taskto:builder:${user}:${workspace}:${conversation}`,
            JSON.stringify({ space, app, appCreatedAt, conversationCreatedAt, since: 0 }),
          )
          localStorage.setItem(`taskto:builder-pane:${user}:${workspace}:${conversation}`, 'preview')
        },
        {
          user: s.ids.owner,
          workspace: s.ids.workspace,
          conversation: s.ids.builderConversation,
          conversationCreatedAt: s.ids.builderConversationCreatedAt,
          space,
          app,
          appCreatedAt,
        },
      )
      await s.go(s.path('apps', `build-${s.ids.builderConversation}`))
    },
    ready: (s) => text(s, 'A draft holds your changes.'),
  })),
  {
    name: 'app-publish-personal',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps'))
      await s.page.getByRole('button', { name: `More actions for ${s.ids.draftName}` }).click()
      await s.page.getByRole('menuitem', { name: 'Publish…' }).click()
    },
    ready: (s) => s.page.getByRole('dialog', { name: `Publish ${s.ids.draftName}` }),
  },
  {
    name: 'app-publish-shared',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps'))
      await s.page.getByRole('button', { name: `More actions for ${s.ids.sharedDraftName}` }).click()
      await s.page.getByRole('menuitem', { name: 'Publish…' }).click()
      await s.page.getByRole('dialog').getByRole('button', { name: 'Publish…' }).click()
    },
    ready: (s) => s.page.getByRole('button', { name: /Publish for / }),
  },
  {
    name: 'app-standalone',
    phase: 'seeded',
    show: (s) => s.go(s.path('run', `${s.ids.space}-${s.ids.componentsApp}`)),
    ready: (s) => [
      heading(s, COMPONENTS_APP_NAME),
      text(s, 'Submit'),
      s.page.getByRole('link', { name: 'Open in taskto.ai' }),
    ],
  },
  {
    name: 'routines',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations', 'routines')),
    ready: (s) => [heading(s, 'Routines'), s.page.getByRole('link', { name: 'Morning summary' })],
  },
  {
    name: 'routine-open',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations', `routines:${s.ids.routine}`)),
    ready: (s) => [heading(s, 'Morning summary'), text(s, 'Run history')],
  },
  {
    name: 'routine-edit',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('conversations', `routines:${s.ids.routine}`))
      await s.page.getByRole('button', { name: 'Edit routine' }).click()
    },
    ready: (s) => [
      s.page.getByRole('button', { name: 'Save changes' }),
      s.page.getByRole('radiogroup', { name: 'Tell me' }),
    ],
  },
  {
    name: 'routine-paused',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations', `routines:${s.ids.pausedRoutine}`)),
    ready: (s) => [heading(s, 'Weekly digest'), s.page.getByRole('button', { name: 'Resume' })],
  },
  {
    name: 'routine-new',
    phase: 'seeded',
    show: (s) => s.go(s.path('conversations', 'routines:new')),
    ready: (s) => [heading(s, 'New routine'), s.page.getByRole('button', { name: 'Create routine' })],
  },
  {
    name: 'app-components',
    phase: 'seeded',
    show: (s) => s.go(s.path('apps', `${s.ids.space}-${s.ids.componentsApp}`)),
    ready: (s) => [heading(s, COMPONENTS_APP_NAME), text(s, 'Submit')],
  },
  {
    name: 'app-schedules',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps', `${s.ids.space}-${s.ids.componentsApp}`))
      await openAbout(s)
      await text(s, 'Runs on its own', true).scrollIntoViewIfNeeded()
    },
    ready: (s) => text(s, 'Runs the “Submit” action'),
  },
  {
    name: 'app-about-closed',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps', `${s.ids.space}-${s.ids.componentsApp}`))
      const toggle = s.page.getByRole('button', { name: 'About this app' })
      await toggle.waitFor()
      for (let tries = 0; tries < 4 && (await toggle.getAttribute('aria-expanded')) !== 'false'; tries++)
        await toggle.click()
      await toggle.scrollIntoViewIfNeeded()
    },
    ready: (s) => [s.page.getByRole('button', { name: 'About this app' }), text(s, 'Needs attention', true)],
  },
  {
    name: 'app-components-end',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps', `${s.ids.space}-${s.ids.componentsApp}`))
      await text(s, 'Submit', true).scrollIntoViewIfNeeded()
    },
    ready: (s) => [text(s, 'Submit', true), text(s, 'Safety notes', true)],
  },
  {
    name: 'app-offline-ready',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps', `${s.ids.space}-${s.ids.componentsApp}`))
      await openAbout(s)
      await s.page.getByRole('button', { name: `Download ${COMPONENTS_APP_NAME} for offline use` }).click()
      await text(s, /^Ready offline, /).waitFor({ timeout: 30000 })
      await text(s, /^Ready offline, /).scrollIntoViewIfNeeded()
    },
    ready: (s) => [text(s, /^Ready offline, /)],
  },
  {
    name: 'app-records',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps', `${s.ids.space}-${s.ids.componentsApp}`))
      await s.page.locator('.ui-page-header').first().getByRole('button', { name: 'More actions' }).click()
      await s.page.getByRole('menuitemcheckbox', { name: 'Records and changes' }).click()
      await text(s, 'Riverside depot', true).first().waitFor()
    },
    ready: (s) => [text(s, 'Riverside depot', true).first(), text(s, /matching records/)],
  },
  {
    name: 'app-effects',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps', `${s.ids.space}-${s.ids.componentsApp}`))
      await openAbout(s)
      await s.page.getByRole('button', { name: /^Follow-up steps/ }).click()
      await s.page
        .getByText(/file already exists where this app wanted to write/i)
        .first()
        .waitFor({ timeout: 30000 })
      await s.page.getByRole('list', { name: 'The app’s effects' }).scrollIntoViewIfNeeded()
    },
    ready: (s) => [s.page.getByRole('list', { name: 'The app’s effects' })],
  },
  {
    name: 'app-record',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps', `${s.ids.space}-${s.ids.componentsApp}`))
      await s.page.locator('.ui-page-header').first().getByRole('button', { name: 'More actions' }).click()
      await s.page.getByRole('menuitemcheckbox', { name: 'Records and changes' }).click()
      await s.page
        .getByRole('button', { name: /^Open record \d+$/ })
        .first()
        .click()
    },
    ready: (s) => [heading(s, /^Record \d+$/), text(s, /^Record changes$/)],
  },
  {
    name: 'app-capture',
    phase: 'seeded',
    show: (s) => s.go(s.path('apps', `${s.ids.space}-${s.ids.captureApp}`)),
    ready: (s) => [heading(s, CAPTURE_APP_NAME), text(s, 'Take a photo', true)],
  },
  {
    name: 'app-capture-end',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('apps', `${s.ids.space}-${s.ids.captureApp}`))
      await text(s, 'Save the visit', true).scrollIntoViewIfNeeded()
    },
    ready: (s) => [text(s, 'Save the visit', true), s.page.getByLabel(/Code \(type it/)],
  },
  {
    name: 'app-builder',
    phase: 'seeded',
    show: (s) => s.go(s.path('apps', `edit-${s.ids.space}-${s.ids.app}`)),
    ready: (s) => [heading(s, 'Edit with AI'), text(s, `Editing ${s.ids.appName}, in`)],
  },
  ...['en', 'pt-BR'].flatMap((locale) =>
    ['services', 'sources'].map((queue) => ({
      name: `app-requests-${queue}-${locale.toLowerCase()}`,
      phase: 'seeded',
      locale,
      show: async (s) => {
        await s.go(s.path('admin', 'integration-approvals'))
        const choice =
          queue === 'sources'
            ? locale === 'en'
              ? 'Data sources'
              : 'Fontes de dados'
            : locale === 'en'
              ? 'Outside services'
              : 'Serviços externos'
        await s.page.getByRole('radio', { name: choice }).click()
      },
      ready: (s) => [
        s.page.getByRole('button', {
          name:
            locale === 'en'
              ? queue === 'services'
                ? 'Review the request of Invoicing'
                : 'Review the request of My usage'
              : queue === 'services'
                ? 'Revisar o pedido de Invoicing'
                : 'Revisar o pedido de My usage',
        }),
      ],
    })),
  ),
  {
    name: 'inbox',
    phase: 'seeded',
    show: (s) => s.go(s.path('inbox')),
    ready: (s) => [heading(s, 'Notifications'), text(s, INBOX_CARD)],
  },
  ...['stripe', 'square', 'meta', 'email_imap', 'google_drive', 'microsoft_files'].map((provider) => ({
    name: `integration-form-${provider.replaceAll('_', '-')}`,
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('admin', 'integrations'))
      await s.page.getByRole('button', { name: 'Connect a service' }).click()
      await s.page.getByLabel('Service', { exact: true }).selectOption(provider)
      await s.page.getByLabel('Name', { exact: true }).fill('example-service')
    },
    ready: (s) => [s.page.getByRole('heading', { name: 'Connect an outside service' })],
  })),
  ...[
    'chat-defaults',
    'memory',
    'providers',
    'cli-accounts',
    'skills',
    'agent-profiles',
    'search',
    'dictation',
    'storage',
  ].map((tab) => ({
    name: `member-settings-${tab}`,
    phase: 'seeded',
    member: true,
    show: (s) => s.go(s.path('settings', tab)),
    ready: (s) => [heading(s, SETTINGS_HEADINGS[`settings/${tab}`])],
  })),
  {
    name: 'settings-filter-email',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('settings', 'profile'))
      await s.page.getByRole('searchbox', { name: 'Find a settings page' }).fill('email')
    },
    ready: (s) => [text(s, 'pages match'), s.page.getByRole('link', { name: /Notification settings/ })],
  },
  {
    name: 'settings-computers-empty',
    phase: 'seeded',
    show: (s) => showComputers(s),
    ready: (s) => [heading(s, 'Your computers'), text(s, 'No computers yet')],
  },
  {
    name: 'settings-computers-paired',
    phase: 'seeded',
    show: (s) => showComputers(s, true),
    ready: (s) => [heading(s, 'Your computers'), text(s, 'Studio laptop'), text(s, 'Running now:')],
  },
  {
    name: 'settings-computers-pair',
    phase: 'seeded',
    show: async (s) => {
      await showComputers(s)
      await s.page.getByRole('button', { name: 'Pair a computer' }).first().click()
    },
    ready: (s) => [heading(s, 'Pair a computer'), text(s, 'What pairing a computer means')],
  },
  {
    name: 'settings-computers-remove',
    phase: 'seeded',
    show: async (s) => {
      await showComputers(s, true)
      await s.page.getByRole('button', { name: 'Remove Studio laptop' }).click()
    },
    ready: (s) => [heading(s, 'Remove Studio laptop?')],
  },
  ...['payment', 'message'].map((kind) => ({
    name: `integration-events-${kind}-synthetic`,
    phase: 'seeded',
    show: async (s) => {
      const payment = kind === 'payment'
      await s.page.route('**/api/workspaces/*/integrations', (route) =>
        route.fulfill({
          json: {
            integrations: [
              {
                id: 999,
                provider: payment ? 'square' : 'email_imap',
                kind: payment ? 'payments' : 'messages',
                display_name: payment ? 'Sample Square account' : 'Sample mailbox',
                name: 'sample',
                mode: 'test',
              },
            ],
          },
        }),
      )
      await s.page.route('**/integrations/999/events', (route) =>
        route.fulfill({
          json: {
            events: [
              {
                id: 1,
                kind: 'payment.succeeded',
                state: 'applied',
                amount_minor: 12000,
                currency: 'EUR',
                occurred_at: '2026-11-26T12:00:00Z',
                livemode: false,
                attempts: 1,
                retriable: false,
              },
            ],
            next_before: 0,
          },
        }),
      )
      await s.page.route('**/integrations/999/payment-links/unresolved', (route) =>
        route.fulfill({
          json: {
            payment_links: [
              {
                effect_id: 31,
                app_id: 4,
                app_name: 'Invoices',
                space_id: s.ids.space,
                record_id: 88,
                amount: '120.00',
                currency: 'EUR',
                since: '2026-11-26T12:00:00Z',
                waiting: false,
                can_confirm: true,
                attempt_seq: 0,
                attempt_sends: 1,
                attempts: [
                  {
                    reference: 'a'.repeat(32),
                    kind: 'payment_link',
                    object_id: '',
                    object_verified: false,
                    account_id: 'sample',
                    mode: 'test',
                    first_sent_at: '2026-11-26T12:00:00Z',
                  },
                ],
              },
            ],
          },
        }),
      )
      await s.go(s.path('admin', 'integration-events'))
    },
    ready: (s) => [
      heading(s, 'Service activity'),
      text(s, kind === 'payment' ? 'What to check at Square' : 'There are no payment events for this integration.'),
    ],
  })),
  ...[false, true].map((hasAccount) => ({
    name: hasAccount ? 'admin-coding-agents-shared' : 'admin-coding-agents-empty',
    phase: 'seeded',
    show: async (s) => {
      await s.page.route(
        '**/api/workspaces/*/cli-accounts',
        async (route) => {
          await route.fulfill({
            json: {
              enabled: true,
              mode: 'own_else_shared',
              default_mode: 'own_else_shared',
              accounts: hasAccount
                ? [
                    {
                      id: 999,
                      cli: 'codex',
                      name: 'Codex',
                      label: 'Company key',
                      base_url: 'https://api.openai.com',
                      model: '',
                      api_key: 'set',
                      limits: [],
                      limits_at: null,
                      created_at: '2026-01-01T00:00:00Z',
                    },
                  ]
                : [],
            },
          })
        },
        { times: 1 },
      )
      await s.go(s.path('admin', 'cli-accounts'))
    },
    ready: (s) => [
      heading(s, SETTINGS_HEADINGS['admin/cli-accounts']),
      text(s, hasAccount ? 'Codex (Company key)' : 'No shared accounts yet.'),
    ],
  })),
  ...SETTINGS_TABS.map((tab) => ({
    name: tab.replace('/', '-'),
    phase: 'seeded',
    show: async (s) => {
      await s.page.unroute('**/server-settings')
      await s.go(s.path(...tab.split('/')))
    },
    ready: (s) => [heading(s, SETTINGS_HEADINGS[tab])],
  })),
  ...[
    ['settings-data-two-workspaces', false, 'Your data from all workspaces'],
    ['settings-delete-two-workspaces', true, 'Download data from Team'],
  ].map(([name, deleting, ready]) => ({
    name,
    phase: 'seeded',
    show: async (s) => {
      await s.page.route('**/api/me', async (route) => {
        const response = await route.fetch()
        const body = await response.json()
        body.workspaces.push({ id: 9999, name: 'Team', role: 'member' })
        await route.fulfill({ response, json: body })
      })
      await s.go(s.path('settings', 'data'))
      if (deleting) {
        await s.page.getByRole('button', { name: 'Delete my account…' }).click()
        await s.page.getByRole('button', { name: 'Download data from Team' }).waitFor()
        await s.page
          .getByRole('heading', { name: 'Delete your account' })
          .evaluate((element) => element.scrollIntoView({ block: 'start' }))
      }
    },
    ready: (s) => [heading(s, SETTINGS_HEADINGS['settings/data']), text(s, ready)],
  })),
  {
    name: 'cloud-files-connected',
    phase: 'seeded',
    show: async (s) => {
      await s.page.route('**/api/workspaces/*/spaces/*/integrations', (route) =>
        route.fulfill({
          json: {
            integrations: [
              { id: 987, display_name: 'Work Drive', kind: 'files', provider: 'google_drive', status: 'active' },
            ],
          },
        }),
      )
      await s.page.route('**/api/workspaces/*/integrations/987/connection', (route) =>
        route.fulfill({
          json: { state: 'connected', account: 'ana@example.com', managed_available: false, custom_available: true },
        }),
      )
      await s.go(s.path('settings', 'connections'))
    },
    ready: (s) => [heading(s, 'Cloud files'), text(s, 'Google account ana@example.com')],
    cleanup: async (s) => {
      await s.page.unroute('**/api/workspaces/*/spaces/*/integrations')
      await s.page.unroute('**/api/workspaces/*/integrations/987/connection')
    },
  },
  {
    name: 'admin-spaces-members',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('admin', 'spaces'))
      await s.page.getByRole('button', { name: 'Manage Product team' }).click()
    },
    ready: (s) => [
      s.page.getByRole('dialog', { name: 'Product team' }),
      text(s, 'Editors can read and change content'),
    ],
  },
  {
    name: 'admin-spaces-archive',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('admin', 'spaces'))
      await s.page.getByRole('button', { name: 'Manage Product team' }).click()
      await s.page.getByRole('button', { name: 'Archive', exact: true }).click()
    },
    ready: (s) => [s.page.getByRole('alertdialog', { name: 'Archive Product team?' })],
  },
  {
    name: 'workspace-switcher',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('admin', 'general'))
      await s.page.getByLabel('Workspace name').fill('Field Studio')
      await s.page.getByRole('button', { name: 'Save', exact: true }).click()
      const switcher = s.page.getByRole('button', { name: 'Workspace: Field Studio' })
      await openDrawerFor(s, switcher)
      await switcher.click()
    },
    ready: (s) => [s.page.getByRole('button', { name: 'Workspace: Field Studio' }), s.page.getByRole('menu')],
  },
  ...[
    ['server-settings-about', 'About these settings', 'After you save one, this page offers to restart the server'],
    ['server-setting-info', 'About CLI workers', 'Where the value comes from'],
  ].map(([name, button, ready]) => ({
    name,
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('server', 'agents'))
      await s.page.getByRole('button', { name: button, exact: true }).click()
    },
    ready: (s) => [s.page.getByRole('region', { name: button, exact: true }).getByText(ready)],
  })),
  {
    name: 'server-public-address-confirm',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('server', 'email'))
      await s.page.getByRole('button', { name: 'Edit Public address' }).click()
      await s.page.getByLabel('Public address', { exact: true }).fill('https://workspace.example.com')
      await s.page
        .locator('.server-setting', { hasText: 'public_url' })
        .getByRole('button', { name: 'Save', exact: true })
        .click()
    },
    ready: (s) => [s.page.getByRole('alertdialog', { name: 'Change the public address?' })],
  },
  {
    name: 'server-retention-confirm',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('server', 'retention'))
      await s.page.getByRole('button', { name: 'Edit Audit log retention' }).click()
      await s.page.getByLabel('Audit log retention', { exact: true }).fill('30')
      await s.page
        .locator('.server-setting', { hasText: 'audit_retention' })
        .getByRole('button', { name: 'Save', exact: true })
        .click()
    },
    ready: (s) => [s.page.getByRole('alertdialog', { name: 'Keep records for a shorter time?' })],
  },
  {
    name: 'server-model-chooser',
    phase: 'seeded',
    show: async (s) => {
      await s.page.route('**/server-settings', async (route) => {
        if (route.request().method() !== 'GET') return route.continue()
        const response = await route.fetch()
        const body = await response.json()
        const setting = body.settings.find((item) => item.name === 'dictation_local')
        setting.source = 'screen'
        setting.models = setting.models.map((item) =>
          item.model === setting.value ? { ...item, state: 'failed' } : item,
        )
        await route.fulfill({ response, json: body })
      })
      await s.go(s.path('server', 'speech'))
      await s.page.getByRole('button', { name: 'Edit Local dictation model' }).click()
      await s.page.locator('.server-setting', { hasText: 'dictation_cache' }).evaluate((row) => {
        row.style.visibility = 'hidden'
      })
    },
    ready: (s) => [s.page.getByLabel('Local dictation model', { exact: true })],
  },
  {
    name: 'account-menu',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('home'))
      const account = s.page.getByRole('button', { name: `Account: ${owner.name}` })
      await openDrawerFor(s, account)
      await account.click()
    },
    ready: (s) => [greeting(s), s.page.getByRole('menuitem', { name: 'Sign out' })],
  },
  {
    name: 'desk-tip',
    phase: 'seeded',
    only: 'desktop',
    show: async (s) => {
      await s.go(s.path('home'))
      await s.page.waitForLoadState('networkidle')
      await s.page.getByRole('button', { name: /^Desktop: / }).click()
      await s.page.getByRole('menuitem', { name: 'New tab' }).click()
    },
    ready: (s) => [s.page.getByRole('button', { name: 'Dismiss desktop tip' })],
  },
  {
    name: 'desks-menu',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('home'))
      await s.page.waitForLoadState('networkidle')
      if (s.page.viewportSize().width > 900) {
        await s.page.getByRole('button', { name: /^Desktop: / }).click()
        return
      }
      const account = s.page.getByRole('button', { name: `Account: ${owner.name}` })
      await openDrawerFor(s, account)
      await account.click()
      await s.page.getByRole('menuitem', { name: 'Desktops' }).click()
      await s.page.getByRole('button', { name: /^Desktop: / }).click()
    },
    ready: (s) => [s.page.getByRole('menu', { name: 'Your desktops' })],
  },
  {
    name: 'desk-two-tabs',
    phase: 'seeded',
    show: async (s) => {
      await s.go(s.path('home'))
      await s.page.waitForLoadState('networkidle')
      await saveDeskTabs(s, ['home', 'boards'])
      await s.go(s.path('home'))
    },
    cleanup: (s) => saveDeskTabs(s, ['home']),
    ready: (s) => [
      s.page
        .getByRole('tablist')
        .or(s.page.getByRole('button', { name: 'Tabs, 2 open' }))
        .first(),
    ],
  },
  {
    name: 'desk-drop-zone',
    phase: 'seeded',
    only: 'desktop',
    show: async (s) => {
      await s.go(s.path('home'))
      await s.page.waitForLoadState('networkidle')
      await saveDeskTabs(s, ['boards', 'home'])
      await s.go(s.path('boards', `${s.ids.space}:${s.ids.board}`))
      const page = s.page
      const tab = await page.getByRole('tab', { name: 'Home' }).boundingBox()
      const pane = await page.locator('.desk-pane').first().boundingBox()
      await page.mouse.move(tab.x + tab.width / 2, tab.y + tab.height / 2)
      await page.mouse.down()
      await page.mouse.move(pane.x + pane.width / 2, pane.y + pane.height / 2, { steps: 12 })
      await page.mouse.move(pane.x + pane.width - 40, pane.y + pane.height / 2, { steps: 8 })
    },
    cleanup: async (s) => {
      await s.page.keyboard.press('Escape')
      await s.page.mouse.up()
      await saveDeskTabs(s, ['home'])
    },
    ready: (s) => [s.page.locator('.desk-drop-zone')],
  },
  {
    name: 'drawer',
    phase: 'seeded',
    only: 'phone',
    show: async (s) => {
      await s.go(s.path('home'))
      await s.page.getByRole('button', { name: 'Open the menu' }).click()
    },
    ready: (s) => [greeting(s), sectionsLink(s, 'Boards')],
  },
  {
    name: 'rail-drawer',
    phase: 'seeded',
    only: 'tablet',
    show: async (s) => {
      await s.go(s.path('home'))
      await s.page.getByRole('button', { name: 'Open the menu' }).click()
    },
    ready: (s) => [greeting(s), sectionsLink(s, 'Boards')],
  },
]

const narrowPane = {
  name: 'desk-narrow-pane',
  phase: 'seeded',
  only: 'desktop',
  show: async (s) => {
    // Keep one pane phone-sized even on an ultrawide. Each viewport has its
    // own proportions, so supply the layout to this page alone.
    const share = 400 / s.page.viewportSize().width
    const children = ['home', 'apps'].map((section) => ({
      group: section,
      active: `${section}Tab`,
      tabs: [{ id: `${section}Tab`, path: s.path(section) }],
    }))
    const layout = { v: 1, focus: 'home', root: { split: 'row', sizes: [share, 1 - share], children } }
    await s.page.route(`**/api/workspaces/${s.ids.workspace}/desks/main`, async (route) => {
      const response = await route.fetch()
      await route.fulfill({ response, json: { ...(await response.json()), layout } })
    })
    await s.go(s.path('home'))
  },
  ready: (s) => [
    s.page.locator('[data-pane="home"]').getByText(`From ${s.ids.homeApp}`),
    s.page.locator('[data-pane="apps"]').getByText(s.ids.appName),
  ],
}

export function captures({ responsive = false } = {}) {
  const sizes = responsive ? RESPONSIVE_SIZES : SIZES
  const screens = responsive ? [...SCREENS, narrowPane] : SCREENS
  const combos = sizes.flatMap((size) => THEMES.map((theme) => ({ size, theme, dir: `${size.name}-${theme}` })))
  return PHASES.flatMap((phase) =>
    screens
      .filter((screen) => screen.phase === phase)
      .flatMap((screen) =>
        combos
          .filter((c) => !screen.only || screen.only === (c.size.layout ?? c.size.name))
          .map((c) => ({ id: `${c.dir}/${screen.name}`, screen, ...c })),
      ),
  )
}

const hidden = new Set()
export const hide = (value) => {
  if (typeof value === 'string' && value.length >= 6) hidden.add(value)
}
export const redact = (value) => {
  let out = String(value).replace(/setup_token=\S+/g, 'setup_token=[hidden]')
  for (const secret of hidden) out = out.split(secret).join('[hidden]')
  return out
}

export function withoutPlaywrightDebug(debug) {
  const kept = String(debug ?? '')
    .split(/[\s,]+/)
    .filter((entry) => entry && !/^-?pw:/.test(entry))
  return kept.length > 0 ? [...kept, '-pw:*'].join(',') : undefined
}

export function createCleanup() {
  const tasks = []
  const exits = []
  let running
  const cleanup = {
    closing: false,
    add(undo, now) {
      if (now) exits.push(now)
      if (cleanup.closing) {
        Promise.resolve()
          .then(undo)
          .catch(() => {})
        return
      }
      tasks.push(undo)
    },
    run() {
      cleanup.closing = true
      running ??= (async () => {
        for (const undo of tasks.reverse())
          await Promise.resolve()
            .then(undo)
            .catch(() => {})
      })()
      return running
    },
    last() {
      for (const now of exits.reverse()) {
        try {
          now()
        } catch {}
      }
    },
  }
  return cleanup
}

export function trapSignals(cleanup, { signals = ['SIGINT', 'SIGTERM', 'SIGHUP'], target = process, exit, say } = {}) {
  const leave = exit ?? ((code) => process.exit(code))
  const log = say ?? ((msg) => console.error(msg))
  const handlers = signals.map((signal) => {
    const handler = () => {
      log(`${signal}: stopping the server and removing the temporary data`)
      cleanup.run().finally(() => leave(128 + osConstants.signals[signal]))
    }
    target.on(signal, handler)
    return [signal, handler]
  })
  return () => {
    for (const [signal, handler] of handlers) target.off(signal, handler)
  }
}

const READY_LINE = /taskto listening addr=(\S+).*web_app_built=(\w+)/
const SETUP_TOKEN = /setup_token=([A-Za-z0-9_-]{43})/

export function launch({ bin, args, env, timeoutMs = 60_000, killAfterMs = 10_000, track = () => {} }) {
  const proc = spawn(bin, args, { env, stdio: ['ignore', 'ignore', 'pipe'], detached: true })
  let logs = ''
  const running = () => proc.pid !== undefined && proc.exitCode === null && proc.signalCode === null
  const signalGroup = (signal) => {
    try {
      process.kill(-proc.pid, signal)
    } catch {
      try {
        proc.kill(signal)
      } catch {}
    }
  }
  const groupAlive = () => {
    try {
      process.kill(-proc.pid, 0)
      return true
    } catch {
      return false
    }
  }
  let stopping
  const server = {
    proc,
    logs: () => redact(logs),
    stop() {
      stopping ??= new Promise((done) => {
        if (proc.pid === undefined || (!running() && !groupAlive())) return done()
        const hard = setTimeout(() => signalGroup('SIGKILL'), killAfterMs)
        const settle = () => {
          if (running()) return
          if (!groupAlive()) {
            clearTimeout(hard)
            return done()
          }
          setTimeout(settle, 20)
        }
        proc.once('exit', settle)
        signalGroup('SIGTERM')
        settle()
      })
      return stopping
    },
    kill() {
      if (running()) signalGroup('SIGKILL')
    },
  }
  proc.stderr.on('error', () => {})
  track(server)
  return new Promise((ok, fail) => {
    let settled = false
    const timer = setTimeout(() => reject(new Error('the server did not start in time')), timeoutMs)
    const reject = (err) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      server.stop().then(() => fail(Object.assign(err, { server })))
    }
    proc.stderr.on('data', (chunk) => {
      logs = (logs + chunk).slice(-100_000)
      if (settled) return
      const addr = logs.match(READY_LINE)
      const token = logs.match(SETUP_TOKEN)
      if (!addr || !token) return
      hide(token[1])
      if (addr[2] !== 'true') return reject(new Error('the web app is not built into the binary: run make build'))
      settled = true
      clearTimeout(timer)
      server.base = `http://${addr[1]}`
      server.token = token[1]
      ok(server)
    })
    proc.on('error', (e) => reject(new Error(`the server did not start: ${e.code ?? 'error'}`)))
    proc.on('exit', (code, signal) => {
      const exited = () => reject(new Error(`the server exited (${code ?? signal})`))
      if (proc.stderr.readableEnded || proc.stderr.destroyed) return exited()
      proc.stderr.once('end', exited)
      proc.stderr.once('close', exited)
      setTimeout(exited, 2_000).unref()
    })
  })
}

async function startServer(dir, { cleanup }) {
  const bin = process.env.TASKTO_SCREENS_BIN || join(repo, 'bin/taskto')
  const env = Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith('TASKTO_')))
  const start = (flags) => {
    if (cleanup.closing) throw new Error('interrupted')
    return launch({
      bin,
      env,
      args: ['-addr', '127.0.0.1:0', '-data-dir', join(dir, 'data'), '-insecure-cookies', ...flags],
      track: (server) =>
        cleanup.add(
          () => server.stop(),
          () => server.kill(),
        ),
    })
  }
  const server = await start([])
  return Object.assign(server, { agent: 'off: synthetic fixtures' })
}

export class ApiFailure extends Error {
  constructor(method, path, status, code) {
    super(`${method} ${path}: ${status ?? 'no answer'}${code ? ` (${code})` : ''}`)
    this.name = 'ApiFailure'
  }
}

const safeCode = (value) => (typeof value === 'string' && /^[A-Za-z0-9_.-]{1,60}$/.test(value) ? value : undefined)

export function createClient(base, { fetchImpl = fetch, timeoutMs = 30_000 } = {}) {
  const jar = new Map()
  const remember = (res) => {
    for (const line of res.headers.getSetCookie?.() ?? []) {
      const [pair, ...attrs] = line.split(';')
      const at = pair.indexOf('=')
      if (at < 1) continue
      const name = pair.slice(0, at).trim()
      const value = pair.slice(at + 1).trim()
      const gone = value === '' || attrs.some((a) => /^\s*max-age=0*\s*$/i.test(a))
      if (gone) jar.delete(name)
      else {
        jar.set(name, value)
        hide(value)
      }
    }
  }
  return {
    cookies: () => [...jar].map(([name, value]) => ({ name, value, url: base })),
    async call(method, path, body) {
      let res
      try {
        res = await fetchImpl(`${base}${path}`, {
          method,
          headers: {
            ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
            ...(jar.size > 0 ? { Cookie: [...jar].map(([name, value]) => `${name}=${value}`).join('; ') } : {}),
          },
          body: body === undefined ? undefined : JSON.stringify(body),
          signal: AbortSignal.timeout(timeoutMs),
        })
      } catch (err) {
        throw new ApiFailure(method, path, undefined, safeCode(err?.cause?.code) ?? safeCode(err?.name))
      }
      remember(res)
      if (!res.ok) {
        const code = await res
          .json()
          .then((b) => safeCode(b?.code))
          .catch(() => undefined)
        throw new ApiFailure(method, path, res.status, code)
      }
      if (res.status === 204) return null
      return res.json().catch(() => {
        throw new ApiFailure(method, path, res.status, 'not_json')
      })
    },
  }
}

export const MANIFEST = '.screens-manifest.json'
const OWN = /^[a-z]+-(?:light|dark)\/[a-z0-9-]+$/

const manifestIsLink = (outDir) => lstatSync(join(outDir, MANIFEST), { throwIfNoEntry: false })?.isSymbolicLink()

export function readManifest(outDir) {
  try {
    if (manifestIsLink(outDir)) return new Set()
    const list = JSON.parse(readFileSync(join(outDir, MANIFEST), 'utf8')).captures
    return new Set(list.filter((id) => typeof id === 'string' && OWN.test(id)))
  } catch {
    return new Set()
  }
}

export function recordCaptures({ outDir, written, failed = [], prune = false }) {
  if (manifestIsLink(outDir)) throw new Error(`${MANIFEST} is a symbolic link: not writing through it`)
  const before = readManifest(outDir)
  const remove = new Set(failed.filter((id) => before.has(id) && !written.has(id)))
  if (prune) for (const id of before) if (!written.has(id)) remove.add(id)
  for (const id of remove) rmSync(join(outDir, `${id}.png`), { force: true })
  const next = new Set([...before].filter((id) => !remove.has(id)))
  for (const id of written) next.add(id)
  mkdirSync(outDir, { recursive: true })
  const temporary = join(outDir, `${MANIFEST}.${process.pid}.tmp`)
  try {
    writeFileSync(temporary, `${JSON.stringify({ captures: [...next].sort() }, null, 2)}\n`, { flag: 'wx' })
    renameSync(temporary, join(outDir, MANIFEST))
  } catch (err) {
    rmSync(temporary, { force: true })
    throw err
  }
  return { removed: [...remove].sort() }
}

export const runSucceeded = ({ failures, issues, strict }) => failures.length === 0 && !(strict && issues.size > 0)

export function createRecorder({ outDir, written, owned = new Set(), failedIds, skipped, failures }) {
  let recorded = false
  return (prune) => {
    if (recorded) return
    recorded = true
    try {
      recordCaptures({ outDir, written, failed: [...failedIds, ...skipped], prune })
    } catch (err) {
      const reason = `could not update ${MANIFEST}: ${redact(String(err.message).split('\n')[0])}`
      console.error(reason)
      failures.push(reason)
      for (const id of written) if (!owned.has(id)) rmSync(join(outDir, `${id}.png`), { force: true })
    }
  }
}

export const READY_TIMEOUT = 15_000

export async function awaitReady(screen, s, timeout = READY_TIMEOUT) {
  if (typeof screen.ready !== 'function') throw new Error(`${screen.name} has no ready check`)
  const checks = [screen.ready(s)].flat().filter(Boolean)
  if (checks.length === 0) throw new Error(`${screen.name} has an empty ready check`)
  try {
    await Promise.all(checks.map((check) => check.first().waitFor({ state: 'visible', timeout })))
  } catch (err) {
    throw new Error(`${screen.name} is not what the screen shows (ready check): ${String(err.message).split('\n')[0]}`)
  }
}

export async function captureOne(c, s, { outDir, written, owned = new Set(), readyTimeout = READY_TIMEOUT }) {
  try {
    await c.screen.show(s)
    await awaitReady(c.screen, s, readyTimeout)
    await s.page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
    await s.page.evaluate(() =>
      document.fonts.ready.then(
        () => new Promise((frame) => requestAnimationFrame(() => requestAnimationFrame(frame))),
      ),
    )
    await awaitReady(c.screen, s, readyTimeout)
    await c.screen.beforeCapture?.(s)
    const file = join(outDir, `${c.id}.png`)
    if (!owned.has(c.id) && lstatSync(file, { throwIfNoEntry: false })) {
      throw new Error(`${c.id}.png is there and this script did not write it: not replacing it`)
    }
    mkdirSync(join(outDir, c.dir), { recursive: true })
    await s.page.screenshot({ path: file, animations: 'disabled', caret: 'hide' })
    written.add(c.id)
    return { ok: true }
  } catch (err) {
    return { ok: false, error: redact(String(err.message).split('\n')[0]) }
  } finally {
    await c.screen.cleanup?.(s)
  }
}

const isoDay = (offset) => {
  const d = new Date()
  d.setDate(d.getDate() + offset)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

async function seed({ api, base, workspace, agent }) {
  const W = `/api/workspaces/${workspace}`
  const { spaces } = await api('GET', `${W}/spaces`)
  const mine = spaces.find((s) => s.kind === 'private') ?? spaces[0]
  const team = await api('POST', `${W}/spaces`, { name: 'Product team' })
  await api('POST', `${W}/integrations`, {
    provider: 'stripe',
    name: 'sample-shop',
    display_name: 'Sample shop',
    secrets: { api_key: `${['sk', 'test'].join('_')}_${'a'.repeat(24)}` },
    settings: {},
    max_amount_minor: 50000,
    currencies: ['EUR'],
  })
  const P = `${W}/spaces/${mine.id}`
  const T = `${W}/spaces/${team.id}`

  const docs = {
    'welcome.md':
      '# Welcome\n\nThis is the **knowledge base**. Notes live here as Markdown.\n\n## Getting started\n\n- Write a note\n- Ask the agent to summarise it\n- Link it to a card\n\n> Everything is versioned in git.\n\n```sh\ntaskto backup --out backup.tar.gz\n```\n\n| Plan | Seats | Price |\n|---|---:|---:|\n| Solo | 1 | 0 |\n| Team | 10 | 49 |\n',
    'launch/plan.md':
      '# Launch plan\n\nShip the beta in two weeks.\n\n1. Finish onboarding\n2. Write the launch post\n3. Record the demo\n',
    'launch/post.md': '# Launch post\n\nDraft of the announcement.\n',
    'meetings/weekly-planning.md':
      '# Weekly planning\n\nAttendees: Ana, Bruno, Carla.\n\n## Decisions\n\n- Keep the launch date.\n',
    'meetings/weekly-planning-with-a-very-long-title-that-should-wrap-or-truncate-gracefully.md':
      '# Weekly\n\nNotes.\n',
    'ideas.md': '# Ideas\n\n- A quotas view\n- Email digests\n',
    'Launch planning.whiteboard.json': JSON.stringify({
      version: 1,
      shapes: [
        { id: 's1', type: 'sticky', x: 40, y: 40, w: 160, h: 110, rotation: 0, text: 'Ship the beta', color: 'amber' },
        { id: 's2', type: 'sticky', x: 240, y: 60, w: 160, h: 110, rotation: 0, text: 'Write the post', color: 'blue' },
        { id: 's3', type: 'rect', x: 460, y: 40, w: 180, h: 100, rotation: 0, text: 'Demo', color: 'green' },
        { id: 's4', type: 'ellipse', x: 120, y: 220, w: 160, h: 100, rotation: 0, text: 'Launch', color: 'pink' },
        {
          id: 's5',
          type: 'arrow',
          x: 200,
          y: 150,
          w: 60,
          h: 70,
          rotation: 0,
          text: '',
          color: 'violet',
          points: [
            [200, 150],
            [260, 220],
          ],
        },
        { id: 's6', type: 'text', x: 340, y: 240, w: 200, h: 40, rotation: 0, text: 'Two weeks to go', color: 'teal' },
      ],
    }),
  }
  for (const [path, content] of Object.entries(docs))
    await api(
      'PUT',
      `${P}/docs/${path}`,
      path.endsWith('.whiteboard.json')
        ? { content_base64: Buffer.from(content).toString('base64'), message: `Add ${path}` }
        : { content, message: `Add ${path}` },
    )
  const retired = await api('PUT', `${P}/docs/retired-notes.md`, {
    content: '# Retired notes\n\nAn old checklist.\n',
    message: 'Add retired-notes.md',
  })
  await api('DELETE', `${P}/docs/retired-notes.md`, { base_version: retired.doc.version })
  await api('PUT', `${T}/docs/handbook.md`, { content: '# Handbook\n\nHow the team works.\n', message: 'Add handbook' })

  const cards = [
    [
      'Write the launch post',
      'todo',
      {
        due: isoDay(-3),
        labels: ['launch', 'writing'],
        body: 'Draft, review, publish.\n\n- [ ] Outline\n- [ ] Draft\n',
      },
    ],
    ['Record the demo video', 'todo', { due: isoDay(9), labels: ['launch'] }],
    [
      'Fix the onboarding checklist copy so that it reads well on small phones and long languages',
      'doing',
      { labels: ['onboarding', 'copy', 'i18n'], due: isoDay(1) },
    ],
    ['Review the pricing page', 'doing', {}],
    ['Quotas: design the usage view', 'backlog', { labels: ['design'] }],
    ['Email digests', 'backlog', {}],
    ['Audit log filters', 'backlog', { blocked_reason: 'waiting for the audit log API' }],
    ['Dark mode contrast pass', 'review', { labels: ['design', 'a11y'] }],
    ['Set up backups', 'done', {}],
    ['Invite the team', 'done', {}],
  ]
  const board = (await api('GET', `${P}/boards`)).boards[0]
  for (const [title, column, extra] of cards)
    await api('POST', `${P}/boards/${board.id}/cards`, { title, column, ...extra })
  const card = (await api('GET', `${P}/boards/${board.id}/cards`)).cards.find((c) => c.title === cards[0][0])
  await api('POST', `${P}/boards/${board.id}/cards/${card.id}/comments`, {
    body: 'First outline is in `launch/post.md`.',
  })
  await api('POST', `${P}/boards/${board.id}/cards/${card.id}/comments`, {
    body: 'Looks good. Can we add the pricing table?',
  })

  const teamBoard = await api('POST', `${T}/boards`, { name: 'Launch' })
  await api('POST', `${T}/boards`, { name: 'Support' })
  for (const [title, column, extra] of cards.slice(0, 5))
    await api('POST', `${T}/boards/${teamBoard.id}/cards`, { title, column, ...extra })

  const invite = await api('POST', `${W}/invites`, { email: 'bruno@example.com', role: 'member' })
  hide(invite.token)
  hide(colleague.password)
  const other = createClient(base)
  const bruno = await other.call('POST', '/api/invites/accept', {
    token: invite.token,
    name: colleague.name,
    password: colleague.password,
  })
  await api('POST', `${T}/members`, { user_id: bruno.user.id, role: 'editor' })
  const ownerId = (await api('GET', '/api/me')).user.id
  const assigned = await other.call('POST', `${T}/boards/${teamBoard.id}/cards`, {
    title: INBOX_CARD,
    column: 'todo',
    assignee: { kind: 'user', id: ownerId },
  })
  await other.call('POST', `${T}/boards/${teamBoard.id}/cards/${assigned.id}/comments`, {
    body: `@[${owner.name}](user:${ownerId}) can you take a look before Friday?`,
  })
  await api('POST', `${W}/invites`, { email: 'carla@example.com', role: 'member' })
  await api('POST', `${W}/tokens`, { name: 'laptop' })

  const { templates } = await api('GET', `${W}/app-templates`)
  const apps = []
  for (const template of templates.filter((t) => !t.needs_board).slice(0, 3)) {
    const app = await api('POST', `${P}/app-templates/${template.id}/install`, {})
    if (Object.keys(app.draft?.integrations ?? {}).length === 0)
      await api('POST', `${P}/apps/${app.id}/publish`, { version: app.version, acknowledge: [] })
    apps.push(app)
  }
  {
    const effects = [
      { kind: 'create_document', space_id: mine.id, path: 'visits/{{id}}.md', content: 'Site: {{site}}\n' },
      { kind: 'create_document', space_id: mine.id, path: 'visits/log.md', content: 'First visit: {{site}}\n' },
    ]
    const definition = {
      ...COMPONENTS_APP,
      actions: { ...COMPONENTS_APP.actions, add: { kind: 'insert', effects } },
      schedules: {
        daily: {
          action: 'add',
          calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], at: '09:00', time_zone: 'Europe/Lisbon' },
          values: { site: 'Scheduled visit' },
        },
      },
    }
    const app = await api('POST', `${P}/apps`, { name: COMPONENTS_APP_NAME, definition })
    await api('POST', `${P}/apps/${app.id}/publish`, { version: app.version, acknowledge: [] })
    apps.componentsApp = app.id
    const visits = [
      ['North pumping station', 3.5],
      ['Riverside depot', 1.25],
      ['Old mill substation', 6],
    ]
    for (const [i, [site, hours]] of visits.entries()) {
      await api('POST', `${P}/apps/${app.id}/actions`, {
        name: 'add',
        surfaceId: `app-${app.id}`,
        sourceComponentId: 'a-save',
        timestamp: new Date().toISOString(),
        context: { site, hours },
        operation: `screens-visit-${i}`,
      })
    }
  }
  {
    const app = await api('POST', `${P}/apps`, { name: CAPTURE_APP_NAME, definition: CAPTURE_APP })
    await api('POST', `${P}/apps/${app.id}/publish`, { version: app.version, acknowledge: [] })
    apps.captureApp = app.id
  }
  const personalDraft = await api('POST', `${P}/apps`, { name: 'Personal draft', definition: CAPTURE_APP })
  const sharedDraft = await api('POST', `${T}/apps`, { name: 'Team draft', definition: CAPTURE_APP })
  const builderConversation = agent.startsWith('on')
    ? await api('POST', `${W}/conversations`, { title: 'Build an app' })
    : null
  for (const [name, kind] of [
    ['Invoicing', 'integrations'],
    ['My usage', 'data-sources'],
  ]) {
    const template = templates.find((item) => item.name === name)
    const app = await api('POST', `${P}/app-templates/${template.id}/install`, {})
    const slots = await api('GET', `${P}/apps/${app.id}/${kind}`)
    const slot = slots.slots[0]
    await api('POST', `${P}/apps/${app.id}/${kind}/${encodeURIComponent(slot.slot)}/request`, {
      contract_hash: slot.contract_hash,
    })
  }
  const available = (await api('GET', `${W}/home/available`)).apps ?? []
  let homeApp
  for (const app of available.slice(0, 3)) {
    for (const widget of (app.widgets ?? []).slice(0, 2)) {
      await api('POST', `${W}/home/items`, {
        kind: 'widget',
        space_id: app.space_id,
        app_id: app.app_id,
        widget: widget.id ?? widget,
      })
      homeApp ??= app.name
    }
    if (app.pin) await api('POST', `${W}/home/items`, { kind: 'pin', space_id: app.space_id, app_id: app.app_id })
  }

  const routineBody = {
    prompt: 'Summarize what changed on my boards since yesterday and list what needs a reply.',
    calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], at: '08:00', time_zone: 'Europe/Lisbon' },
    model: { provider: '', model_id: '' },
    notify: 'agent',
  }
  const routine = await api('POST', `${W}/routines`, { ...routineBody, title: 'Morning summary' })
  const pausedRoutine = await api('POST', `${W}/routines`, { ...routineBody, title: 'Weekly digest' })
  await api('PATCH', `${W}/routines/${pausedRoutine.id}`, { paused: true })

  const talk = { id: 999999 }

  return {
    owner: ownerId,
    workspace,
    builderConversation: builderConversation?.id,
    builderConversationCreatedAt: builderConversation?.created_at,
    draft: personalDraft.id,
    draftCreatedAt: personalDraft.created_at,
    sharedDraft: sharedDraft.id,
    sharedDraftCreatedAt: sharedDraft.created_at,
    space: mine.id,
    team: team.id,
    board: board.id,
    teamBoard: teamBoard.id,
    card: card.id,
    app: apps[0].id,
    appName: apps[0].name,
    draftName: personalDraft.name,
    sharedDraftName: sharedDraft.name,
    homeApp: homeApp ?? apps[0].name,
    componentsApp: apps.componentsApp,
    captureApp: apps.captureApp,
    routine: routine.id,
    pausedRoutine: pausedRoutine.id,
    conversation: talk?.id,
    memberCookies: other.cookies(),
  }
}

export const usesConversationFixture = (name) =>
  name === 'conversation' || name === 'conversations' || name.startsWith('conversation-')

export const updatesStatus = (state, now) => ({
  version: 1,
  checked: now.toISOString(),
  channel: 'release',
  recorded_version: 'v1.0.0',
  looked: now.toISOString(),
  last_run: {
    at: now.toISOString(),
    result: state === 'failed' ? 'failed' : 'up-to-date',
    ...(state === 'failed' ? { code: 'backup' } : {}),
  },
  last_change: null,
  needs_person: null,
  running: null,
  requests: null,
  available: state === 'available' ? { version: 'v1.1.0', manual_upgrade: false } : null,
})

export const backupReport = (state, now) => {
  const at = (hours) => new Date(now.getTime() + hours * 3_600_000).toISOString()
  return state === 'backup-stalled'
    ? {
        health: 'late',
        last_success: at(-72),
        last_attempt: at(-48),
        reported_at: at(-48),
        next_attempt: at(-47.5),
        due_by: at(-46),
        last_error: 'upload failed',
        last_error_at: at(-48),
      }
    : { health: 'ok', last_success: at(0), reported_at: at(0), next_attempt: at(24), due_by: at(26) }
}

async function main() {
  const { values } = parseArgs({
    options: {
      out: { type: 'string' },
      only: { type: 'string' },
      list: { type: 'boolean', default: false },
      responsive: { type: 'boolean', default: false },
      strict: { type: 'boolean', default: false },
    },
  })
  const only = (values.only ?? process.env.TASKTO_SCREENS_ONLY ?? '')
    .split(',')
    .map((t) => t.trim())
    .filter(Boolean)
  const plan = captures({ responsive: values.responsive }).filter(
    (c) => only.length === 0 || only.some((t) => c.id.includes(t)),
  )
  if (values.list) {
    for (const c of plan) console.log(c.id)
    return 0
  }
  if (plan.length === 0) {
    console.error(`no capture’s name contains ${only.map((t) => `"${t}"`).join(' or ')}: see --list`)
    return 1
  }
  const outDir = resolve(values.out || process.env.TASKTO_SCREENS_OUT || join(repo, 'web/screens'))
  const started = Date.now()
  const say = (msg) => console.log(msg)

  const cleanup = createCleanup()
  const untrap = trapSignals(cleanup)
  process.once('exit', () => cleanup.last())

  const debug = withoutPlaywrightDebug(process.env.DEBUG)
  if (debug === undefined) delete process.env.DEBUG
  else process.env.DEBUG = debug
  hide(owner.password)

  const dir = mkdtempSync(join(tmpdir(), 'tt-screens-'))
  const removeDir = () => rmSync(dir, { recursive: true, force: true })
  cleanup.add(removeDir, removeDir)

  const owned = readManifest(outDir)
  const failures = []
  const issues = new Set()
  const skipped = []
  const written = new Set()
  const failedIds = []
  let server
  let done = 0

  const record = createRecorder({ outDir, written, owned, failedIds, skipped, failures })
  cleanup.add(() => record(false))

  try {
    const { chromium } = await import('playwright')

    server = await startServer(dir, { cleanup })
    say(`server up (agent runtime ${server.agent})`)
    const browser = await chromium.launch({ handleSIGINT: false, handleSIGTERM: false, handleSIGHUP: false })
    cleanup.add(() => browser.close())

    const contexts = new Map()
    const contextFor = async ({ size, theme, dir: name, screen }, cookies) => {
      const session = screen.member
        ? 'member-seeded'
        : screen.phase.startsWith('member')
          ? screen.phase
          : cookies
            ? 'in'
            : 'out'
      const key = `${name}:${session}:${screen.locale ?? 'en'}`
      if (!contexts.has(key)) {
        const context = await browser.newContext({
          baseURL: server.base,
          viewport: { width: size.width, height: size.height },
          colorScheme: theme,
          hasTouch: size.touch === true,
          locale: screen.locale ?? 'en-US',
          timezoneId: 'UTC',
        })
        if (cookies) await context.addCookies(cookies)
        context.setDefaultTimeout(15_000)
        contexts.set(key, context)
      }
      return contexts.get(key)
    }

    const watch = (page, phase, id) => {
      const quiet = phase === 'first-run' || phase === 'signed-out'
      const note = (text) => issues.add(`${id}: ${redact(text)}`)
      page.on('console', (m) => {
        if (m.type() !== 'error') return
        if (quiet && /status of 401/.test(m.text())) return
        note(`console: ${m.text().slice(0, 300)}`)
      })
      page.on('pageerror', (e) => note(`page error: ${e.message.slice(0, 300)}`))
      page.on('requestfailed', (r) => {
        if (/ERR_ABORTED/.test(r.failure()?.errorText ?? '')) return
        note(`request failed: ${r.method()} ${new URL(r.url()).pathname} ${r.failure()?.errorText ?? ''}`)
      })
      page.on('response', (r) => {
        if (r.status() < 400 || (quiet && r.status() === 401)) return
        note(`HTTP ${r.status()}: ${r.request().method()} ${new URL(r.url()).pathname}`)
      })
    }

    const capture = async (c, cookies, ids, workspace) => {
      const context = await contextFor(c, c.screen.member ? ids.memberCookies : cookies)
      const page = await context.newPage()
      watch(page, c.screen.phase, c.id)
      if (usesConversationFixture(c.screen.name)) {
        const state = c.screen.name.startsWith('conversation-') ? c.screen.name.slice('conversation-'.length) : null
        const conversation = {
          id: 999999,
          workspace_id: workspace,
          title: 'Plan the launch week',
          role: 'owner',
          owner: { id: 1, name: owner.name },
          created_at: new Date().toISOString(),
          updated_at: new Date().toISOString(),
          archived_at: state === 'archived' ? new Date().toISOString() : null,
        }
        await page.route(`**/api/workspaces/${workspace}/conversations/999999`, (route) =>
          state === 'gone'
            ? route.fulfill({ status: 404, json: { error: 'not found', code: 'conversation_not_found' } })
            : route.fulfill({ json: conversation }),
        )
        const sample = {
          provider: 'sample',
          name: 'Sample',
          scope: 'instance',
          models: [
            { id: 'sample', name: 'Sample' },
            { id: 'other', name: 'Other model' },
          ],
        }
        if (state !== null) {
          await page.route(`**/api/workspaces/${workspace}/models`, (route) =>
            route.fulfill({ json: { providers: [sample] } }),
          )
          await page.route(`**/api/workspaces/${workspace}/conversations/999999/continue-models`, (route) =>
            route.fulfill({ json: { providers: [sample] } }),
          )
        }
        const talk = [
          { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Summarise the launch plan.' }] },
          {
            id: 2,
            kind: 'pi.assistant',
            model: [
              {
                role: 'assistant',
                content: [{ type: 'toolCall', id: 'a', name: 'list_docs', arguments: { space_id: ids.space } }],
              },
            ],
          },
          {
            id: 3,
            kind: 'pi.tool',
            model: [
              {
                role: 'toolResult',
                toolCallId: 'a',
                toolName: 'list_docs',
                content: [{ type: 'text', text: '{"docs":[]}' }],
                isError: false,
              },
            ],
          },
          {
            id: 4,
            kind: 'pi.assistant',
            model: [{ role: 'assistant', content: [{ type: 'text', text: SAMPLE_REPLY }] }],
          },
        ]
        const entries =
          state === 'new'
            ? []
            : state === 'failed'
              ? [
                  talk[0],
                  {
                    id: 2,
                    kind: 'pi.assistant',
                    model: [
                      { role: 'assistant', content: [], stopReason: 'error', errorMessage: 'rate limit reached' },
                    ],
                  },
                ]
              : talk
        await page.route(`**/api/workspaces/${workspace}/conversations/999999/entries`, (route) =>
          route.fulfill({ json: { entries: [] } }),
        )
        await page.route(`**/api/workspaces/${workspace}/conversations/999999/members`, (route) =>
          route.fulfill({ json: { members: [] } }),
        )
        await page.route(`**/api/workspaces/${workspace}/conversations/999999/share-availability`, (route) =>
          route.fulfill({ json: { private_attachments: false, private_reads: 'none', private_reads_causes: [] } }),
        )
        await page.route(`**/api/workspaces/${workspace}/conversations/999999/model`, (route) =>
          route.fulfill({ json: { provider: 'sample', model_id: 'sample' } }),
        )
        await page.route(`**/api/workspaces/${workspace}/conversations`, (route) =>
          route.fulfill({ json: { conversations: [conversation] } }),
        )
        await page.addInitScript(
          ({ fixture, lost }) => {
            const OriginalEventSource = window.EventSource
            window.EventSource = new Proxy(OriginalEventSource, {
              construct(target, args) {
                if (!String(args[0]).includes('/conversations/999999/events')) return Reflect.construct(target, args)
                const stream = { onopen: null, onmessage: null, close() {} }
                setTimeout(() => {
                  if (lost) {
                    stream.onerror?.(new Event('error'))
                    return
                  }
                  stream.onopen?.(new Event('open'))
                  stream.onmessage?.(
                    new MessageEvent('message', {
                      data: JSON.stringify({ type: 'value', value: { entries: fixture } }),
                    }),
                  )
                }, 0)
                return stream
              },
            })
          },
          { fixture: entries, lost: state === 'reconnecting' },
        )
      }
      if (c.screen.name.startsWith('server-status-')) {
        const state = c.screen.name.slice('server-status-'.length)
        const now = new Date()
        await page.route(`**/api/workspaces/${workspace}/updates`, (route) =>
          route.fulfill({
            json: {
              configured: true,
              running_version: 'v1.0.0',
              status: updatesStatus(state, now),
              request: { available: false, reason: 'unsupported' },
            },
          }),
        )
        await page.route(`**/api/workspaces/${workspace}/backup`, (route) =>
          route.fulfill({ json: backupReport(state, now) }),
        )
      }
      const s = {
        page,
        ids,
        agent: server.agent.startsWith('on'),
        path: (section, item) =>
          `/w/${workspace}/${section === 'inbox' ? 'notifications' : section}${item ? `/${encodeURIComponent(item)}` : ''}`,
        go: async (path) => {
          await page.goto(path, { waitUntil: 'domcontentloaded' })
        },
      }
      try {
        const result = await captureOne(c, s, { outDir, written, owned })
        if (result.ok) done++
        else {
          failures.push(`${c.id}: ${result.error}`)
          failedIds.push(c.id)
        }
      } finally {
        await page.close().catch(() => {})
      }
    }

    const runPhase = async (phase, cookies, ids, workspace) => {
      const todo = plan.filter((c) => c.screen.phase === phase)
      for (const c of todo) if (c.screen.needsAgent && !server.agent.startsWith('on')) skipped.push(c.id)
      const byScreen = Map.groupBy(
        todo.filter((c) => !skipped.includes(c.id)),
        (c) => c.screen.name,
      )
      // Extra sizes must not multiply the number of concurrent Chromium pages.
      const limit = SIZES.length * THEMES.length
      for (const group of byScreen.values()) {
        for (let i = 0; i < group.length; i += limit) {
          await Promise.all(group.slice(i, i + limit).map((c) => capture(c, cookies, ids, workspace)))
        }
      }
    }

    await runPhase('first-run', undefined)

    const client = createClient(server.base)
    const api = client.call
    const me = await api('POST', '/api/setup', {
      email: owner.email,
      name: owner.name,
      password: owner.password,
      workspace_name: owner.workspace,
      setup_token: server.token,
    })
    const workspace = me.workspaces[0].id
    const session = client.cookies()

    await runPhase('empty', session, {}, workspace)
    if (plan.some((c) => c.screen.phase.startsWith('member'))) {
      const invite = await api('POST', `/api/workspaces/${workspace}/invites`, {
        email: 'fresh@example.com',
        role: 'member',
      })
      hide(invite.token)
      const member = createClient(server.base)
      await member.call('POST', '/api/invites/accept', {
        token: invite.token,
        name: 'Fresh Member',
        password: colleague.password,
      })
      await runPhase('member', member.cookies(), {}, workspace)
      if (plan.some((c) => c.screen.phase === 'member-pt')) {
        await member.call('PATCH', '/api/me', { locale: 'pt-BR' })
        await runPhase('member-pt', member.cookies(), {}, workspace)
      }
    }
    const needsSeed = plan.some((c) => c.screen.phase === 'seeded')
    if (needsSeed) {
      say('seeding the sample data')
      const ids = await seed({ api, base: server.base, workspace, agent: server.agent })
      await runPhase('seeded', session, ids, workspace)
    }
    await runPhase('signed-out', undefined)
  } catch (err) {
    failures.push(`the run stopped: ${redact(String(err.message).split('\n')[0])}`)
    const log = (server ?? err.server)?.logs?.().trim()
    if (log) console.error(`server log (last lines):\n${log.split('\n').slice(-15).join('\n')}`)
  } finally {
    record(only.length === 0 && runSucceeded({ failures, issues, strict: values.strict }))
    await cleanup.run()
    untrap()
  }

  const seconds = Math.round((Date.now() - started) / 1000)
  say(`${done} of ${plan.length - skipped.length} captures written to ${outDir} in ${seconds} s`)
  if (skipped.length > 0)
    say(
      `${skipped.length} skipped, they need the agent runtime: ${[...new Set(skipped.map((id) => id.split('/')[1]))].join(', ')}`,
    )
  if (issues.size > 0) {
    say(`\nthe browser reported ${issues.size} problem${issues.size === 1 ? '' : 's'}:`)
    for (const i of [...issues].sort()) say(`  ${i}`)
  } else {
    say('the browser reported no console error and no failed request')
  }
  if (failures.length > 0) {
    say(`\n${failures.length} failed:`)
    for (const f of failures) say(`  ${f}`)
  }
  return runSucceeded({ failures, issues, strict: values.strict }) ? 0 : 1
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  process.exitCode = await main()
}
