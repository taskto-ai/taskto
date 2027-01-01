import '@fontsource-variable/bricolage-grotesque/wght.css'
import '@fontsource-variable/inter/wght.css'
import '@fontsource-variable/jetbrains-mono/wght.css'
import '../../src/ui/index.css'
import '../../src/styles.css'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import { ConversationsPage } from '../../src/conversations/ConversationsPage'
import type { EventSourceFactory } from '../../src/conversations/useConversationStream'
import { initLocale } from '../../src/i18n'

const params = new URLSearchParams(window.location.search)
const scenario = params.get('s') ?? 'chat'
if (params.get('lang')) localStorage.setItem('taskto.locale', params.get('lang') as string)

const now = Date.now()
const ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString()

const reads = scenario === 'turn-reader'

const conv = (id: number, title: string, minutes: number) => ({
  id,
  workspace_id: 1,
  role: reads ? 'viewer' : 'owner',
  owner: { id: 1, name: 'Ana' },
  title,
  archived_at: null,
  created_at: ago(minutes + 30),
  updated_at: ago(minutes),
  cli_permissions: 'ask',
})
const list = [
  {
    ...conv(7, scenario.startsWith('cli') ? 'Fix the failing tests' : 'Plan the launch week', 2),
    cli_permissions: scenario === 'cli-allow' ? 'allow_all' : 'ask',
  },
  { ...conv(6, '', 60 * 26), excerpt: 'Summarise the weekly notes and highlight the decisions' },
  conv(5, 'Expense tracker with receipts', 60 * 24 * 3),
  conv(4, 'Onboarding checklist copy', 60 * 24 * 5),
]

let n = 100
const user = (text: string) => ({ id: n++, kind: 'pi.user', model: [{ role: 'user', content: text }] })
const said = (text: string, calls: { name: string; args?: unknown }[] = []) => ({
  id: n++,
  kind: 'pi.assistant',
  model: [
    {
      role: 'assistant',
      content: [
        ...(text ? [{ type: 'text', text }] : []),
        ...calls.map((c, i) => ({ type: 'toolCall', id: `c${n}-${i}`, name: c.name, arguments: c.args ?? {} })),
      ],
      stopReason: calls.length ? 'toolUse' : 'stop',
    },
  ],
})
const result = (call: string, name: string, text: string, details?: unknown, isError = false) => ({
  id: n++,
  kind: 'pi.tool',
  model: [
    {
      role: 'toolResult',
      toolCallId: call,
      toolName: name,
      content: [{ type: 'text', text }],
      details,
      isError,
    },
  ],
})
const tool = (name: string, text: string, args: unknown = {}, details?: unknown, isError = false) => {
  const call = said('', [{ name, args }])
  const id = (call.model[0].content[0] as { id: string }).id
  return [call, result(id, name, text, details, isError)]
}

const attempt = (errorMessage: string) => ({
  id: n++,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [], stopReason: 'error', errorMessage }],
})
const boom = '500: {"message":"upstream exploded","type":"server_error"}'
const fourAttempts = () => [attempt(boom), attempt(boom), attempt(boom), attempt(boom)]

const savedApp = {
  id: 1,
  space_id: 2,
  name: 'Expenses',
  archived_at: null,
  version: 1,
  rows: 1,
  access: {
    roles: ['builder', 'publisher', 'user', 'data_manager', 'reader'],
    restricted: false,
    view: true,
    design: true,
    publish: true,
    submit: true,
    manage_roles: true,
    read_records: 'all',
    modify_records: 'all',
  },
  live: {
    number: 1,
    definition_version: 1,
    requires: ['component.Text'],
    published_at: ago(10),
    published_by: null,
    live: true,
  },
  unpublished_changes: false,
  draft: { definition_version: 1, requires: ['component.Text'] },
}

function chatEntries() {
  return [
    user('List the documents in my knowledge base and summarise the launch plan.'),
    ...tool('list_documents', '6 documents'),
    ...tool('read_document', '# Launch plan', { path: 'launch/plan.md' }),
    said(
      'You have six documents. The launch plan sets the beta for **December 8** and has three steps left:\n\n- Finish onboarding\n- Write the launch post\n- Record the demo',
    ),
    user('Make me a small app to track expenses with receipts.'),
    ...tool('create_app', JSON.stringify(savedApp)),
    said('Done. **Expenses** is saved in Private and published: add a row to try it.'),
    user('Add a card to my board: “Book the launch call”, due next Friday.'),
    said('', [{ name: 'create_card' }]),
    {
      id: n++,
      kind: 'pi.assistant',
      model: [
        {
          role: 'assistant',
          content: [],
          stopReason: 'error',
          errorMessage: 'The provider is rate limited. Try again in a minute.',
        },
      ],
    },
  ]
}

const cliCall = said('', [{ name: 'cli_turn', args: { cli: 'claude', model: 'default' } }])
const cliCallId = (cliCall.model[0].content[0] as { id: string }).id

const cliView = {
  entries: [user('Fix the failing tests in the importer.'), cliCall],
  docs: {
    'pi.live': {
      run: { taskId: 4 },
      tools: [
        {
          callId: cliCallId,
          name: 'cli_turn',
          status: 'running',
          output: '$ go test ./internal/importer/...\n--- FAIL: TestDates (0.01s)\n? Claude Code asks to use Bash',
        },
      ],
    },
  },
}

const find = 'find files -maxdepth 3 -type f | head -100'
const workOutput = [
  'I will start by exploring the knowledge',
  ' base structure, then ask you about the goal, team, and deadline before creating any cards.',
  '▸ shell {"cwd":"/homes/work"}',
  `▸ ${find} ${find}`,
  `? OpenCode asks to use ${find}: ${find}`,
  '  ✓ allowed',
  `▸ ${find} ${find}`,
  '▸ mcp__taskto__search_docs {"query":"launch plan"}',
  '▸ Read {"file_path":"/homes/work/files/launch/plan.md"}',
  `▸ go test ./internal/importer/... -run 'TestDates|TestAmounts|TestCurrencies' -count=1 -race -timeout 5m -tags integration`,
  '  ✗ go test: Exit code 1',
  '# example/importer',
  'dates_test.go:41: got 2026-12-01',
  '',
  '· waiting for another turn to finish',
  'Before I create any cards, I need a few details:',
  '',
  '1. **Goal**: What is the project about, and what outcome do you want to achieve?',
  '2. **Team**: Who is involved (',
  'names/roles), and who will own which parts if you already know?',
  '',
  '```sh',
  'go test ./...',
  '```',
  '',
].join('\n')
const workCall = said('', [{ name: 'cli_turn', args: { cli: 'opencode', model: 'default' } }])
const workCallId = (workCall.model[0].content[0] as { id: string }).id
const workAsked = user('Plan the launch project with me.')

function longEntries() {
  const out: unknown[] = []
  for (let i = 1; i <= 8; i++) {
    out.push(user(`Question ${i}: what is left on the launch plan?`))
    out.push(
      said(`Answer ${i}. Three steps are left:\n\n- Finish onboarding\n- Write the launch post\n- Record the demo`),
    )
  }
  return out
}

const browserHelp = {
  entries: [
    user('Download my statements from the bank.'),
    said('', [
      {
        name: 'browser_help',
        args: { tab: 'T1', reason: 'login', message: 'Sign in to the bank, then press Done.' },
      },
    ]),
  ],
}

const turnAsked = user('Compare the launch plan with last quarter and add what is missing to the board.')
const planPath = 'launch/2027/first-quarter/plans/regional-rollout/launch-plan-with-open-questions.md'
const turnSteps = () => [
  ...tool('search_docs', 'Found 4 files', { query: 'launch plan' }),
  ...tool('read_doc', '# Launch plan', { space_id: 2, path: planPath }),
  ...tool('read_doc', '# Last quarter', { space_id: 2, path: 'reports/q4.md' }),
  ...tool('list_cards', '12 cards', { board_id: 4 }),
  ...tool(
    'create_card',
    'this workspace has reached its limit of open cards',
    { board_id: 4, title: 'Confirm the regional dates with every team before the announcement' },
    undefined,
    true,
  ),
  ...tool('write_doc', 'Saved', { space_id: 2, path: 'launch/missing.md', content: '# Missing' }),
]
const turnAnswer = () =>
  said(
    'The plan is missing **three things** that last quarter had:\n\n- A date for the regional rollout\n- An owner for support\n- A review a week before launch\n\nI saved them in `launch/missing.md`. One card could not be added because the board is full.',
  )
const turnRunning = said('', [{ name: 'read_doc', args: { space_id: 2, path: planPath } }])
const turnRunningId = (turnRunning.model[0].content[0] as { id: string }).id

type View = { entries: unknown[]; before?: number; docs?: Record<string, unknown> }
const views: Record<string, View | undefined> = {
  'tool-states': {
    entries: [
      user('Open the bank and check the browser.'),
      ...tool('browser_help', 'Validation failed for tool browser_help', {}, undefined, true),
      ...tool('search_docs', 'Found invoice', { query: 'invoice' }),
      ...tool('list_spaces', 'error: CLI workers are off on this server', {}, undefined, true),
      ...tool('read_doc', 'Report', { path: 'report.md' }),
      said('The browser could not be opened.'),
    ],
  },
  retries: { entries: [user('Draft the launch post.'), ...fourAttempts()] },
  retrying: {
    entries: [user('Draft the launch post.'), ...fourAttempts()],
    docs: { 'pi.live': { run: { taskId: 5 } } },
  },
  'retried-ok': {
    entries: [
      user('Draft the launch post.'),
      attempt(boom),
      attempt(boom),
      said('Here is the draft: **launching on December 8**.'),
    ],
  },
  stopped: {
    entries: [
      user('Draft the launch post.'),
      { id: n++, kind: 'pi.assistant', model: [{ role: 'assistant', content: [], stopReason: 'aborted' }] },
    ],
  },
  activity: {
    entries: [
      user('Find the invoice and update the report.'),
      ...tool('search_docs', 'Found invoice', { query: 'invoice' }),
      ...tool('read_doc', 'Report', { space_id: 2, path: 'report.md' }),
      ...tool(
        'cli_turn',
        'Done',
        { cli: 'claude' },
        {
          files: [
            {
              changes: [
                { space: 2, path: 'report.md', outcome: 'saved' },
                {
                  space: 2,
                  path: 'deploy.py',
                  outcome: 'saved',
                  secret_findings: [
                    { kind: 'aws_access_key', line: 12 },
                    { kind: 'github_token', line: 40 },
                  ],
                },
                {
                  space: 2,
                  path: 'notes.md',
                  outcome: 'refused',
                  code: 'upload_secret_found',
                  secret_findings: [{ kind: 'private_key', line: 3 }],
                },
                { space: 2, path: 'draft.md', outcome: 'refused', code: 'save_failed' },
                { space: 0, path: 'penguin.svg', outcome: 'refused', code: 'outside_space' },
              ],
            },
          ],
        },
      ),
      said('The report is ready.'),
    ],
  },
  turn: { entries: [turnAsked, ...turnSteps(), turnAnswer()] },
  'turn-live': {
    entries: [turnAsked, said('I will look at both plans first.'), ...turnSteps().slice(0, 6), turnRunning],
    docs: {
      'pi.live': { run: { taskId: 6 }, tools: [{ callId: turnRunningId, name: 'read_doc', status: 'running' }] },
    },
  },
  'turn-reader': {
    entries: [
      turnAsked,
      ...turnSteps().slice(0, 4),
      said('', [{ name: 'private_step' }]),
      ...turnSteps().slice(4, 8),
      turnAnswer(),
    ],
  },
  'steps-live': {
    entries: [workAsked, workCall],
    docs: {
      'pi.live': {
        run: { taskId: 4 },
        tools: [{ callId: workCallId, name: 'cli_turn', status: 'running', output: workOutput }],
      },
    },
  },
  steps: {
    entries: [
      workAsked,
      workCall,
      result(workCallId, 'cli_turn', 'Done', { transcript: workOutput }),
      said('Tell me the goal, the team and the deadline, and I will create the cards.'),
    ],
  },
  'cli-allow': cliView,
  long: { entries: longEntries() },
  flaky: { entries: chatEntries().slice(0, 4) },
  browser: browserHelp,
  'browser-off': browserHelp,
  chat: { entries: chatEntries(), before: 99 },
  running: {
    entries: [
      user('Draft the launch post from the plan, in a friendly tone.'),
      ...tool('read_document', '# Launch plan', { path: 'launch/plan.md' }),
    ],
    docs: {
      'pi.live': {
        run: { taskId: 3 },
        generation: {
          message: {
            role: 'assistant',
            content: [
              { type: 'text', text: 'Here is a first draft.\n\n**We are launching on December 8.** After months of' },
            ],
            stopReason: 'pending',
          },
        },
      },
    },
  },
  cli: cliView,
}

const providers = [
  { provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 'script-1', name: 'Scripted' }] },
  {
    provider: 'cli-claude',
    name: 'Claude Code',
    scope: 'cli',
    models: [{ id: 'default', name: 'its default model' }],
  },
]

const dictationStatus = {
  engine: 'local',
  settings: {
    engine: 'local',
    language: '',
    api: { base_url: '', model: '', api_key: 'not set' },
    accepted_notice: '',
  },
  local: { model: 'parakeet-v3', size_bytes: 690000000, state: 'ready' },
  addons: [],
  credits: [],
  max_seconds: 600,
}
const localModel =
  scenario === 'dictation-consent'
    ? { model: 'parakeet-v3', size_bytes: 690000000, state: 'not_downloaded' }
    : scenario === 'dictation-preparing'
      ? { model: 'parakeet-v3', size_bytes: 690000000, state: 'downloading', progress: 0.4 }
      : null
const dictationGet = localModel
  ? { ...dictationStatus, local: localModel }
  : {
      engine: 'api',
      settings: {
        engine: 'api',
        language: '',
        api: { base_url: 'https://voice.example', model: '', api_key: 'set' },
        accepted_notice: '',
      },
      local: null,
      addons: [],
      credits: [],
      max_seconds: 600,
    }
const dictationReply =
  scenario === 'dictation-downloading'
    ? {
        status: 503,
        body: {
          error: 'the local speech model is downloading (96%)',
          code: 'dictation_local_downloading',
          params: { percent: 96 },
        },
      }
    : scenario === 'dictation-nospeech'
      ? { body: { text: '', engine: 'local' } }
      : params.get('voice')
        ? { body: { text: 'Please move the launch review to Thursday and tell the team.', engine: 'local' } }
        : { status: 500, body: { error: 'engine failed', code: 'dictation_failed' } }

const routes: Record<string, { status?: number; body?: unknown }> = {
  'GET /api/workspaces/1/conversations/7/continue-models': { body: { providers: [] } },
  'POST /api/workspaces/1/dictation/warm': { body: dictationStatus },
  'POST /api/workspaces/1/dictation/transcriptions': dictationReply,
  'GET /api/workspaces/1/conversations': {
    body: { conversations: scenario === 'empty' ? [] : list },
  },
  'GET /api/workspaces/1/conversations?archived=true': { body: { conversations: [] } },
  'GET /api/workspaces/1/conversations/7':
    scenario === 'failed' ? { status: 404, body: { error: 'not found', code: 'not_found' } } : { body: list[0] },
  'GET /api/workspaces/1/conversations/7/members': { body: { members: [] } },
  'GET /api/workspaces/1/spaces': {
    body: { spaces: [{ id: 3, workspace_id: 1, kind: 'private', name: 'Ana', archived_at: null, access: 'write' }] },
  },
  'GET /api/workspaces/1/models': { body: { providers } },
  'GET /api/workspaces/1/conversations/7/model': {
    body: scenario.startsWith('cli')
      ? { provider: 'cli-claude', model_id: 'default' }
      : { provider: 'script', model_id: 'script-1' },
  },
  'GET /api/me/cli-accounts': {
    body: {
      enabled: true,
      mode: 'local',
      accounts: [
        {
          id: 'claude',
          cli: 'claude',
          slot: 1,
          label: '',
          name: 'Claude Code',
          available: true,
          state: scenario.startsWith('cli') ? 'reconnect' : 'connected',
          auth_method: '',
          limits: [],
          limits_at: null,
          login: null,
        },
      ],
    },
  },
  'GET /api/workspaces/1/conversations/7/cli-permissions': {
    body: {
      requests: [
        {
          id: 'q1',
          turn: 't1',
          cli: 'claude',
          tool: 'Bash',
          input: 'go test ./internal/importer/... -run TestDates',
          asked_at: ago(0),
        },
      ],
    },
  },
  'GET /api/me/browser': {
    body: {
      enabled: scenario !== 'browser-off',
      browsers: {
        personal: {
          available: scenario !== 'browser-off',
          running: scenario === 'browser',
          live: scenario === 'browser',
        },
      },
    },
  },
  'GET /api/workspaces/1/dictation': { body: dictationGet },
  'GET /api/workspaces/1/spaces/2/apps/1': { body: savedApp },
  'GET /api/workspaces/1/spaces/2/apps/1/surface?release=1': { body: surface },
  'GET /api/workspaces/1/conversations/7/entries?before=99': {
    status: 503,
    body: { error: 'The agent runtime is off.', code: 'agent_off' },
  },
}

let failedOnce = false
window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
  const url = new URL(String(input), window.location.origin)
  const method = init?.method ?? 'GET'
  if (scenario === 'flaky' && method === 'GET' && url.pathname === '/api/workspaces/1/conversations/7' && !failedOnce) {
    failedOnce = true
    return new Response(JSON.stringify({ error: 'bad gateway' }), {
      status: 502,
      headers: { 'Content-Type': 'application/json' },
    })
  }
  const route = routes[`${method} ${url.pathname}${url.search}`] ?? routes[`${method} ${url.pathname}`]
  const reply = route ?? (method === 'GET' ? { status: 404, body: { error: 'not found' } } : { body: {} })
  return new Response(JSON.stringify(reply.body ?? {}), {
    status: reply.status ?? 200,
    headers: { 'Content-Type': 'application/json' },
  })
}

const streams: EventSourceFactory = () => {
  const es = {
    readyState: 0,
    onopen: null as ((ev: Event) => unknown) | null,
    onmessage: null as ((ev: MessageEvent) => unknown) | null,
    onerror: null as ((ev: Event) => unknown) | null,
    close() {
      es.readyState = 2
    },
  }
  const view = views[scenario] ?? { entries: [] }
  if (scenario !== 'failed')
    setTimeout(
      () => {
        es.readyState = 1
        es.onopen?.(new Event('open'))
        es.onmessage?.(new MessageEvent('message', { data: JSON.stringify({ type: 'value', value: view }) }))
      },
      scenario === 'flaky' ? 800 : 50,
    )
  return es as unknown as ReturnType<EventSourceFactory>
}

await initLocale()
if (params.get('dir') === 'rtl') document.documentElement.dir = 'rtl'
const open = scenario === 'list' || scenario === 'empty' ? undefined : '7'
history.replaceState(null, '', `/w/1/conversations${open ? `/${open}` : ''}${window.location.search}`)
const root = document.getElementById('root') as HTMLElement
root.style.height = '100dvh'
createRoot(root).render(
  <StrictMode>
    <main style={{ height: '100%', display: 'flex', flexDirection: 'column', overflow: 'auto' }}>
      <ConversationsPage workspace={1} open={open} streams={streams} />
    </main>
  </StrictMode>,
)
