import type * as Gen from './api.gen'
import type { Rule } from './apps/rules'
import { browserTimeZone } from './browserZone'
import { has, hasLocal, type Key, type Params, t } from './i18n'
import { announceSecretFindings } from './knowledge/secretFindings'
import { noteServerVersion, SERVER_VERSION_HEADER } from './pwa/update'
import { endSession, loginReplaced, sameSession, sessionUser } from './session'

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly body?: unknown,
  ) {
    super(message)
  }

  get code(): string | undefined {
    const code = (this.body as { code?: unknown } | undefined)?.code
    return typeof code === 'string' ? code : undefined
  }

  get params(): Params | undefined {
    const params = (this.body as { params?: unknown } | undefined)?.params
    return params && typeof params === 'object' ? (params as Params) : undefined
  }
}

export class DisplayError extends Error {}

export class NetworkError extends TypeError {
  constructor(readonly cause: unknown) {
    super(cause instanceof Error ? cause.message : 'network error')
  }
}

export const SESSION_LOST = 'taskto:session-lost'

export const ACCESS_LOST = 'taskto:access-lost'

const ACCESS_LOST_CODES = new Map<unknown, number>([
  ['space_not_found', 404],
  ['workspace_not_found', 404],
  ['workspace_suspended', 403],
])

export type AccessLostScope = { workspace?: number; space?: number }

const accessLostScope = (path: string, code: string): AccessLostScope => {
  const found = /^\/api\/workspaces\/(\d+)(?:\/spaces\/(\d+))?/.exec(path)
  if (!found) return {}
  const workspace = Number(found[1])
  if (code === 'workspace_not_found' || code === 'workspace_suspended') return { workspace }
  return found[2] === undefined ? {} : { workspace, space: Number(found[2]) }
}

export const WORKSPACE_REFUSED = 'taskto:workspace-refused'

export const ME_CHANGED = 'taskto:me-changed'
export const picturePath = '/api/me/picture'
export const pictureURL = (version?: string) => (version ? `${picturePath}/${encodeURIComponent(version)}` : undefined)
export type PictureChange = { user: number; session?: string; picture: string | undefined; stamp: number }
let pictureStamps = 0
export const nextPictureStamp = () => ++pictureStamps

export const WORKSPACE_RENAMED = 'taskto:workspace-renamed'

export const ME_STALE = 'taskto:me-stale'

export type NameChange = { user: number; session?: string; name: string; stamp: number }

let nameStamps = 0
export const nextNameStamp = () => ++nameStamps
export const newestNameStamp = () => nameStamps

const WORKSPACE_CHANGE = /^\/api\/workspaces\/(\d+)(?:\/(?!spaces\/)[^?]*)?(?:\?.*)?$/

export type WorkspaceRefusal = { workspace: number }

const refusedWorkspace = (method: string, path: string): number | null => {
  if (method === 'GET' || method === 'HEAD') return null
  const found = WORKSPACE_CHANGE.exec(path)
  return found ? Number(found[1]) : null
}

export const accessLostConcerns = (e: Event, workspace: number, space: number): boolean => {
  const scope = (e as CustomEvent<AccessLostScope | null>).detail
  return scope?.workspace === workspace && (scope.space === undefined || scope.space === space)
}

export const sessionLostFor = (user: number) => new CustomEvent(SESSION_LOST, { detail: { user } })

export const concernsAccount = (e: Event, signedIn: number | null | undefined): boolean => {
  const user = (e as CustomEvent<{ user?: number } | null>).detail?.user
  return user === undefined || signedIn === null || signedIn === undefined || user === signedIn
}

export const EXPECTED_USER_HEADER = 'X-Taskto-Expected-User'

export const forAccount = (user: number): Record<string, string> => ({ [EXPECTED_USER_HEADER]: String(user) })

export const EXPECTED_SESSION_HEADER = 'X-Taskto-Expected-Session'

export const forLogin = (session: string | undefined): Record<string, string> =>
  session ? { [EXPECTED_SESSION_HEADER]: session } : {}

export const ACCOUNT_CHANGED_EVENT = 'taskto:account-changed'
const ACCOUNT_CHANGED = 'session_account_changed'

export type RequestInit = {
  method?: string
  body?: unknown
  bytes?: Blob
  headers?: Record<string, string>
  signal?: AbortSignal
  keepalive?: boolean
  referrerPolicy?: ReferrerPolicy
  onProgress?: (sent: number) => void
}

export const TIME_ZONE_HEADER = 'X-Time-Zone'

const APP_DATA_ROUTE = /^\/api\/workspaces\/\d+\/spaces\/\d+\/apps\/\d+\/(?:surface|actions|offline|preview)(?:[/?]|$)/

function sendWithProgress(
  path: string,
  { method = 'POST', headers, body, signal }: globalThis.RequestInit,
  onProgress: (sent: number) => void,
): Promise<Response> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    const abort = () => xhr.abort()
    const over = (finish: () => void) => () => {
      signal?.removeEventListener('abort', abort)
      finish()
    }
    xhr.open(method, path)
    xhr.responseType = 'arraybuffer'
    for (const [name, value] of Object.entries(headers ?? {})) xhr.setRequestHeader(name, String(value))
    xhr.upload.onprogress = ({ loaded }) => onProgress(loaded)
    xhr.onload = over(() => {
      const told = xhr
        .getAllResponseHeaders()
        .trim()
        .split(/[\r\n]+/)
        .filter(Boolean)
      const pairs = told.map((line): [string, string] => {
        const colon = line.indexOf(':')
        return [line.slice(0, colon), line.slice(colon + 1).trim()]
      })
      resolve(new Response(xhr.status === 204 ? null : xhr.response, { status: xhr.status, headers: pairs }))
    })
    xhr.onerror = over(() => reject(new TypeError('the request failed')))
    xhr.onabort = over(() => reject(new DOMException('the request was aborted', 'AbortError')))
    if (signal?.aborted) {
      reject(new DOMException('the request was aborted', 'AbortError'))
      return
    }
    signal?.addEventListener('abort', abort)
    xhr.send(body as XMLHttpRequestBodyInit)
  })
}

async function send(path: string, init: RequestInit) {
  const method = init.method ?? 'GET'
  const same = sameSession()
  const replaced = loginReplaced()
  const account = sessionUser()
  const named = Object.keys(init.headers ?? {}).find((h) => h.toLowerCase() === EXPECTED_USER_HEADER.toLowerCase())
  const identified =
    account !== null && method !== 'GET' && method !== 'HEAD' && named === undefined
      ? { ...init.headers, ...forAccount(account) }
      : (init.headers ?? {})
  const zone = APP_DATA_ROUTE.test(path) ? browserTimeZone() : ''
  const extra = zone === '' ? identified : { ...identified, [TIME_ZONE_HEADER]: zone }
  const request: globalThis.RequestInit = {
    method,
    ...(init.signal ? { signal: init.signal } : {}),
    ...(init.keepalive ? { keepalive: true } : {}),
    ...(init.referrerPolicy ? { referrerPolicy: init.referrerPolicy } : {}),
    ...(init.bytes !== undefined
      ? { headers: { ...extra, 'Content-Type': 'application/octet-stream' }, body: init.bytes }
      : init.body !== undefined
        ? { headers: { ...extra, 'Content-Type': 'application/json' }, body: JSON.stringify(init.body) }
        : Object.keys(extra).length > 0
          ? { headers: extra }
          : {}),
  }
  const answer = init.onProgress ? sendWithProgress(path, request, init.onProgress) : fetch(path, request)
  const res = await answer.catch((e: unknown) => {
    throw e instanceof TypeError && !(e instanceof NetworkError) && !init.signal?.aborted ? new NetworkError(e) : e
  })
  noteServerVersion(res.headers.get(SERVER_VERSION_HEADER))
  return { res, extra, same, replaced, method }
}

type Sent = Awaited<ReturnType<typeof send>>

function refuse(
  path: string,
  { res, extra, same, replaced, method }: Sent,
  data: { error?: unknown; code?: string } | null,
): never {
  if (res.status === 401 && same() && !replaced()) {
    endSession()
    const expected = Number(extra[EXPECTED_USER_HEADER as keyof typeof extra])
    window.dispatchEvent(
      Number.isInteger(expected) && expected > 0 ? sessionLostFor(expected) : new Event(SESSION_LOST),
    )
  }
  if (res.status === 409 && data?.code === ACCOUNT_CHANGED && same()) {
    const key = Object.keys(extra).find((h) => h.toLowerCase() === EXPECTED_USER_HEADER.toLowerCase())
    const expected = Number(key === undefined ? undefined : extra[key as keyof typeof extra])
    window.dispatchEvent(new CustomEvent(ACCOUNT_CHANGED_EVENT, { detail: { expected } }))
  }
  if (res.status === 403 && same()) {
    const workspace = refusedWorkspace(method, path)
    if (workspace !== null) {
      window.dispatchEvent(new CustomEvent<WorkspaceRefusal>(WORKSPACE_REFUSED, { detail: { workspace } }))
    }
  }
  if (data?.code !== undefined && ACCESS_LOST_CODES.get(data.code) === res.status) {
    window.dispatchEvent(new CustomEvent(ACCESS_LOST, { detail: accessLostScope(path, data.code) }))
  }
  const message = data && typeof data.error === 'string' ? data.error : `${res.status} ${res.statusText}`
  throw new ApiError(res.status, message, data)
}

export async function api<T>(path: string, init: RequestInit = {}): Promise<T> {
  const sent = await send(path, init)
  if (sent.res.status === 204) return undefined as T
  const data = await sent.res.json().catch((e) => {
    if (init.signal?.aborted || (e as { name?: string } | null)?.name === 'AbortError') throw e
    return null
  })
  if (!sent.res.ok) refuse(path, sent, data)
  if (sent.method !== 'GET') announceSecretFindings(data)
  return data as T
}

export async function apiBytesResponse(path: string, init: RequestInit = {}): Promise<Response> {
  const sent = await send(path, init)
  if (!sent.res.ok) {
    const data = await sent.res.json().catch((e) => {
      if (init.signal?.aborted || (e as { name?: string } | null)?.name === 'AbortError') throw e
      return null
    })
    refuse(path, sent, data)
  }
  return sent.res
}

export async function apiBytes(path: string, init: RequestInit = {}): Promise<ArrayBuffer> {
  return (await apiBytesResponse(path, init)).arrayBuffer()
}

export function errorText(e: unknown, fieldLabels?: ReadonlyMap<string, string>): string {
  if (e instanceof ApiError) {
    if ([502, 503, 504].includes(e.status) && (!e.code || e.code === 'internal')) return t('errors.server_unavailable')
    if (e.status === 408 && (!e.code || !has(`errors.${e.code}`))) return t('errors.request_timed_out')
    if (e.status === 429 && !e.code) return t('errors.too_many_requests')
    if (e.status === 413 && (!e.code || (e.code === 'request_too_large' && e.params?.max === undefined))) {
      return t('errors.payload_too_large')
    }
    const key = e.code && `errors.${e.code}`
    if (key && hasLocal(key)) {
      const params = { ...e.params }
      for (const name of ['field', 'secret'] as const) {
        const code = params[name]
        const label = typeof code === 'string' ? fieldLabels?.get(code) : undefined
        if (label) params[name] = label
      }
      const reasonKey = `${key}_reason.${String(params.reason)}`
      if (
        (e.code === 'desk_invalid' ||
          e.code === 'record_invalid' ||
          e.code === 'agent_policy_invalid' ||
          e.code === 'agent_policy_model_denied') &&
        has(reasonKey)
      )
        params.reason = t(reasonKey as Key)
      const kindKey = `errors.upload_secret_kind.${String(params.kind)}`
      if (e.code === 'upload_secret_found')
        params.kind = t(has(kindKey) ? (kindKey as Key) : 'errors.upload_secret_kind.unknown')
      return t(key as Key, params)
    }
    if (e.code) return t('errors.unknown_code', { code: e.code })
    return t('errors.http', { status: String(e.status) })
  }
  if (e instanceof DisplayError) return e.message
  if (e instanceof NetworkError) return t('errors.network')
  if (e && typeof e === 'object' && 'name' in e && e.name === 'TimeoutError') return t('errors.request_timed_out')
  return t('errors.unexpected')
}

export function codeText(code: string | undefined, params: Params | undefined, said: string): string {
  const key = code && `errors.${code}`
  return key && hasLocal(key) ? t(key as Key, params) : code ? t('errors.unknown_code', { code }) : said
}

export type Workspace = {
  id: number
  name: string
  role: 'admin' | 'member'
  locale?: string
  suspended?: boolean
  require_two_factor?: boolean
  two_factor_enrolment_required?: boolean
  agent_activity_notice_due?: boolean
}
export type ComputerAgent = {
  cli: CliName
  name: string
  state:
    | 'connected'
    | 'reconnect'
    | 'signed_in'
    | 'signed_out'
    | 'not_installed'
    | 'not_allowed'
    | 'no_room'
    | 'unknown'
  account: string
  slot: number
  label: string
  selection: string
  model: string
}

export type AgentComputer = {
  id: number
  name: string
  state: 'ready' | 'waiting' | 'not_here' | 'offline' | 'paused' | 'unsafe' | 'unanswered'
  restricted: boolean
  agents: ComputerAgent[]
}

export type ComputerAgents = {
  blocked: '' | 'off' | 'workspace_off' | 'shared_only' | 'policy'
  computers: AgentComputer[]
}

export type Me = {
  has_password: boolean
  password_login: boolean
  user: { id: number; email: string; name: string; picture?: string; locale?: string; time_zone?: string }
  workspaces: Workspace[]
  can_create_workspace: boolean
  is_operator: boolean
  is_org_admin?: boolean
  computers?: boolean
  session?: string
}

export type SubmissionReply = Gen.SubmissionReply

export type ContinueChoice = {
  provider: string
  name: string
  scope: string
  account?: number
  models: { id: string; name: string }[] | null
  listed?: { id: string; name: string }[]
}

export type LimitWaitStatus = { at: string }
export type ContinueModels = { providers: ContinueChoice[] | null }

export type ContinueRequest = { model: ModelRef; after_entry: number }

export const continueConversation = (base: string, body: ContinueRequest) =>
  api<SubmissionReply>(`${base}/continue`, { method: 'POST', body })

export const continueModels = (base: string) => api<ContinueModels>(`${base}/continue-models`)

export type Effort = 'low' | 'medium' | 'high'

export type Conversation = {
  agent?: Gen.ConversationsConversationAgent
  completed?: boolean
  completion_version?: number
  id: number
  workspace_id: number
  title: string
  archived_at: string | null
  created_at: string
  updated_at: string
  cli_permissions?: 'ask' | 'allow_all'
  effort?: Effort | null
  origin: { kind: 'app' | 'routine' | 'child'; space_id?: number; app_id?: number; routine_id?: number } | null
  role: 'owner' | 'viewer' | 'participant'
  owner: { id: number; name: string }
  held_parts_pending?: boolean
  owner_only?: boolean
  start_notes?: string[]
  account_tools?: string
}

export type ConversationDetail = Conversation & { excerpt?: string }

export type ConversationListItem = ConversationDetail & {
  parent_id?: number
  running: boolean
  pending_questions: number
  model: ModelRef | null
  state_unknown: boolean
  state_unchecked?: boolean
}

export type ActivityDisplay = 'collapsed' | 'while_working' | 'hidden'
export type CliPermission = 'ask' | 'allow_all'
export type DefaultModel = { provider: string; model_id: string }

export type ChatPreferences = {
  agent_id: number | null
  model: DefaultModel | null
  effort: Effort | null
  agent_activity: ActivityDisplay
  cli_permissions: CliPermission
  effective: {
    agent_id: number | null
    model: DefaultModel | null
    effort: Effort | null
    cli_permissions: CliPermission
    notes: string[]
  }
}

export type RecentConversations = { conversations: Conversation[] }

export type ConversationMember = {
  user: { id: number; name: string }
  role: 'viewer' | 'participant'
  added_at: string
}

export type ConversationMembers = { members: ConversationMember[] | null; viewing?: number[] }

export type ModelRef = Gen.ConversationsModelRef

export type LinkSkip = Gen.ConversationsLinkSkip

export type SendReply = Gen.SendReply

export type CliActionKind = 'command' | 'edit' | 'read' | 'web' | 'other'
export type CliQuestion = {
  id: string
  turn: string
  cli: string
  tool: string
  kind?: CliActionKind
  action?: Gen.ConversationsPermissionAction
  input?: string
  input_cut?: boolean
  asked_at: string
  class?: string
  expires_at?: string
}
export type CliQuestions = { requests: CliQuestion[] }

export type Space = {
  id: number
  workspace_id: number
  kind: 'private' | 'shared'
  name: string
  archived_at: string | null
  role?: 'owner' | 'editor' | 'viewer'
  access: 'write' | 'read' | 'none'
  offline_downloads?: boolean
}

export type SpaceDeletionState = 'requested' | 'purging' | 'cancelled' | 'purged'
export type SpaceDeletionPerson = { id: number; name: string }
export type SpaceDeletion = {
  id: number
  space_id: number
  space_generation: number
  state: SpaceDeletionState
  was_archived: boolean
  requested_at: string
  requested_by: SpaceDeletionPerson | null
  purge_after: string
  cancelled_at: string | null
  cancelled_by: SpaceDeletionPerson | null
}

export const spaceDeletionPath = (workspace: number, space: number) => `${ws(workspace)}/spaces/${space}/deletion`

export type WorkspaceDeletion = {
  id: number
  workspace_id: number
  workspace_created_at: string
  state: SpaceDeletionState
  requested_at: string
  requested_by: SpaceDeletionPerson | null
  purge_after: string
  cancelled_at: string | null
  cancelled_by: SpaceDeletionPerson | null
  purge_blocked: string | null
  purge_checked_at: string | null
}

export const workspaceDeletionPath = (workspace: number) => `${ws(workspace)}/deletion`

export type Doc = Gen.Doc

export type WhiteboardSnapshot = Gen.WhiteboardSnapshot
export type WhiteboardOpsReply = Gen.WhiteboardOpsReply
export type WhiteboardImage = Gen.WhiteboardImage
export const WHITEBOARD_FORMAT = 2
export type WhiteboardBound = { id: string; type: string }
export type WhiteboardOp =
  | { op: 'add'; element: Record<string, unknown> }
  | {
      op: 'update'
      id: string
      set?: Record<string, unknown>
      bind?: { add?: WhiteboardBound[]; remove?: string[] }
    }
  | { op: 'delete'; id: string }
  | { op: 'view'; set: Record<string, unknown> }

export async function whiteboardSnapshot(url: string, init: RequestInit = {}): Promise<WhiteboardSnapshot> {
  return api<WhiteboardSnapshot>(`${url}?format=${WHITEBOARD_FORMAT}`, init)
}

export async function whiteboardImage(
  url: string,
  bytes: Blob,
  signal: AbortSignal,
  onProgress: (sent: number) => void,
): Promise<WhiteboardImage> {
  return api<WhiteboardImage>(url, { method: 'PUT', bytes, signal, onProgress })
}

export async function whiteboardOps(
  url: string,
  ops: readonly WhiteboardOp[],
  init: { keepalive?: boolean } = {},
): Promise<WhiteboardOpsReply> {
  return api<WhiteboardOpsReply>(url, { ...init, method: 'POST', body: { format: WHITEBOARD_FORMAT, ops } })
}

export type Board = {
  id: number
  space_id: number
  kind: 'personal' | 'team'
  name: string
  archived_at: string | null
  version: number
}

export type Author = { id: number; name: string; agent: boolean; via?: string } | null

export type Card = {
  id: number
  board_id: number
  title: string
  body: string
  column: 'backlog' | 'todo' | 'doing' | 'review' | 'done' | 'archived'
  archived_from: Card['column'] | null
  assignee: { kind: 'agent' } | { kind: 'user'; id: number; name?: string } | { kind: 'deleted' } | null
  blocked: boolean
  blocked_reason: string | null
  blocked_by: number[]
  docs: string[]
  conversations: string[]
  due: string | null
  labels: string[]
  version: number
  updated_at: string
  updated_by: Author
}

export type AppRole = 'builder' | 'publisher' | 'user' | 'data_manager' | 'reader'
export type RecordScope = 'none' | 'own' | 'all'

export type AppAccess = {
  roles: AppRole[]
  restricted: boolean
  view: boolean
  design: boolean
  publish: boolean
  submit: boolean
  manage_roles: boolean
  read_records: RecordScope
  modify_records: RecordScope
}

export type AppGrant = { user_id: number | null; roles: AppRole[] }

export type DefinitionNeeds = { definition_version: number; requires: string[] }

export type AppRelease = DefinitionNeeds & {
  number: number
  published_at: string
  published_by: Author
  live: boolean
  live_since?: string
  note?: string
  definition?: AppDefinition
}

export type FieldType =
  | 'string'
  | 'number'
  | 'boolean'
  | 'date'
  | 'time'
  | 'choice'
  | 'attachment'
  | 'location'
  | 'signature'
  | 'barcode'
export type AppField = {
  name: string
  type: FieldType
  required?: boolean
  max_length?: number
  min?: number
  max?: number
  options?: string[]
  option_labels?: Record<string, string>
  capture?: 'button' | 'submit'
  format?: string
  editable?: boolean
}

export type AppDefinition = {
  components?: unknown[]
  screens?: { name: string; components: unknown[] | null }[]
  collection: { fields: AppField[] }
  actions: Record<string, { kind: string; effects?: DraftEffect[] }>
}

export type SchemaChange = { change: string; field: string }

export type AppActionKind = 'insert' | 'update' | 'delete' | 'navigate'
export type AppDraft = DefinitionNeeds & {
  components?: unknown[]
  screens?: { name: string; components: unknown[] | null }[]
  collection?: { fields: AppField[] }
  actions?: Record<string, { kind: AppActionKind; effects?: DraftEffect[] }>
  integrations?: Record<string, { kind: string }>
  data_sources?: Record<string, { kind: string; read: string[] | null }>
  schedules?: Record<string, DraftSchedule>
}

export type ScheduleCalendar = Gen.ScheduleCalendar

export type DraftSchedule = { action: string; calendar: ScheduleCalendar }

export type AppSchedule = Gen.AppSchedule

export type AppSchedules = Gen.AppSchedules

export type AppAgentConsent = Gen.AppAgentConsent

export type DraftEffect = {
  kind: EffectKind
  name?: string
  when?: Rule
  space_id?: number
  board_id?: number
  column?: string
  card?: string
  path?: string
  route?: 'board' | 'card' | 'document'
  integration?: string
  amount_field?: string
  currency?: string
  currency_field?: string
  description?: string
  url_field?: string
  id_field?: string
  prompt?: string
  result_field?: string
  to_field?: string
  channel_field?: string
  text_field?: string
  sent_at_field?: string
}

export type EffectTarget = {
  space_id: number
  space?: string
  space_kind?: 'private' | 'shared'
  board_id?: number
  board?: string
}

export type PreviewRow = { id: number; revision: number; data: Record<string, unknown> }
export type PreviewReply = { messages: unknown[]; rows: PreviewRow[]; effects?: AppEffect[] }

export type App = {
  created_at?: string
  origin: string
  id: number
  space_id: number
  name: string
  icon: string
  archived_at: string | null
  version: number
  rows: number
  access: AppAccess
  live: AppRelease | null
  unpublished_changes: boolean
  draft?: AppDraft
  effect_targets?: EffectTarget[]
  needs_board?: boolean
}

export type AppTemplate = {
  icon?: string
  id: string
  version: number
  name: string
  description: string
  recommended_space: 'private' | 'shared'
  needs_board: boolean
  captures: ('attachment' | 'location' | 'signature' | 'barcode')[]
  roles?: { installer: AppRole[]; members?: AppRole[] }
  widgets: string[]
}

export type OfflineApp = {
  app_id: number
  space_id: number
  name: string
  icon: string
  release: number
  definition: {
    definition_version: number
    requires: string[]
    collection: { fields: AppField[] }
    entry?: string
    screens?: { name: string; record?: boolean }[]
    actions: Record<string, { kind: AppActionKind; screen?: string; then?: string }>
    items_day_of?: string
    summaries?: Record<
      string,
      { kind: 'count' | 'sum'; field?: string; where?: unknown; month_of?: string; day_of?: string }
    >
    series?: Record<
      string,
      {
        kind: 'count' | 'sum' | 'avg'
        field?: string
        group_by: string
        bucket?: 'day' | 'week' | 'month'
        last?: number
        split_by?: string
        where?: unknown
      }
    >
  }
  messages: unknown[]
  scope: 'all' | 'own'
  records: number
  total: number
  truncated: boolean
  can_insert: boolean
  captured_at: string
  operations?: Record<string, number>
  modifiable?: number[]
}

export type Widget = {
  id: string
  title: string
  kind: 'summaries' | 'screen' | 'shortcut'
  size?: 'small' | 'medium' | 'large'
  summaries?: { summary: string; label: string }[]
  screen?: string
}

export type Pin = Gen.Pin

export type HomeItem = {
  id?: number
  default_id?: number
  source: 'personal' | 'default'
  kind: 'widget' | 'pin'
  space_id: number
  app_id: number
  app_name: string
  app_icon?: string
  widget_id?: string
  widget?: Widget
  label?: string
  screen?: string
  state: 'ready' | 'unavailable'
  reason?: 'offline' | 'unpublished' | 'removed'
  release?: { number: number; definition_version: number; requires: string[] }
  can_manage?: boolean
}

export type HomeView = {
  built_ins: string[]
  widgets: HomeItem[]
  pins: HomeItem[]
  hidden: HomeItem[]
  limits: { widgets: number; pins: number }
}

export type ChecklistStep = 'invite' | 'provider' | 'space' | 'app' | 'starter_pack' | 'email' | 'backups'
export type Checklist = {
  dismissed: boolean
  complete: boolean
  items: { id: ChecklistStep; state: 'done' | 'todo' | 'skipped'; optional: boolean }[]
}

export type Desk = Gen.Desk
export type DeskSummary = Gen.DeskSummary
export type DeskList = Gen.DeskList
export type DeskLayoutWrite = Gen.DeskLayoutWrite
export type DeskChanged = { error: string; code: 'desk_changed'; current: Desk }
export type ComputerNode = Gen.ComputerNode
export type ComputerDoctor = Gen.ComputerDoctor
export type NodeList = Gen.NodeList
export type NodeFolders = Gen.NodeFolders
export type NodeFolder = Gen.NodesNodeFolder
export type NodeRunningItem = {
  kind: 'turn' | 'job' | 'sign_in' | 'terminal' | 'browser' | 'model'
  name: string
  since: string | null
}
export type NodeActivity = {
  state: 'reported' | 'not_reported' | 'offline' | 'unanswered'
  report: {
    paused: boolean
    refuses: boolean
    restricted: boolean
    app: boolean
    version: string
    running: NodeRunningItem[]
  } | null
}
export type NodePairing = Gen.NodePairing
export type NodeWait = Gen.NodeWait
export type NodeWaitList = Gen.NodeWaitList
export type NodeJob = Gen.NodeJob
export type NodeJobList = Gen.NodeJobList
export type ComputerTerminals = Gen.ComputerTerminals
export type ComputerTerminal = Gen.NodesComputerTerminal
export type OpenedTerminal = Gen.OpenedTerminal
export type ComputerModels = Gen.ComputerModels
export type ComputerModel = Gen.NodesComputerModel

export const NODE_WAIT_HOURS = 24

export const nodeWaits = (workspace: number, conversation: number) =>
  api<NodeWaitList>(`/api/me/nodes/waits?workspace=${workspace}&conversation=${conversation}`)

export const waitForNode = (
  node: number,
  body: { workspace: number; conversation: number; entry: number; content: string; hours: number },
) => api<NodeWait>(`/api/me/nodes/${node}/waits`, { method: 'POST', body })

export const cancelNodeWait = (node: number, wait: number) =>
  api<void>(`/api/me/nodes/${node}/waits/${wait}`, { method: 'DELETE' })
export type NewDesk = Gen.NewDesk
export type DeskRename = Gen.DeskRename
export type DeskOrder = Gen.DeskOrder

export type AvailableApp = {
  space_id: number
  space_name: string
  space_kind: 'private' | 'shared'
  app_id: number
  name: string
  icon: string
  widgets: Widget[]
  pin: Pin | null
  can_set_defaults: boolean
  defaults: { id: number; kind: 'widget' | 'pin'; widget?: string }[]
}

export type RecordAuthor = Gen.AppsAuthor

export type AppRecord = {
  id: number
  revision: number
  data: Record<string, unknown>
  created_at: string
  created_by: RecordAuthor | null
  updated_at: string
  updated_by: RecordAuthor | null
  deleted_at: string | null
  deleted_by: RecordAuthor | null
}

export type EffectKind =
  | 'create_card'
  | 'update_card'
  | 'create_document'
  | 'open_route'
  | 'create_payment_link'
  | 'run_agent'
  | 'send_message'
export type EffectStatus = 'pending' | 'running' | 'done' | 'failed' | 'simulated'
export type AppEffect = {
  id: number
  operation: string
  position: number
  kind: EffectKind
  name?: string
  action: string
  record: number
  record_label?: { type: string; value: string }
  record_revision: number
  status: EffectStatus
  attempts: number
  next_attempt_at: string | null
  error: { code: string; params?: Params } | null
  detail: {
    title?: string
    column?: string
    path?: string
    route?: string
    amount?: string
    currency?: string
    prompt?: string
    result_field?: string
  }
  conversation?: number
  result?: Record<string, unknown>
  created_at?: string
  updated_at?: string
  done_at: string | null
  can_retry: boolean
}
export type AppEffectList = { effects: AppEffect[]; more?: boolean; active: number; failed: number }

export type RecordAggregate = {
  kind: 'count' | 'sum' | 'min' | 'max' | 'avg'
  field?: string
  value: number | string | null
  count: number
}

export type RecordPage = {
  records: AppRecord[]
  next_cursor: string | null
  total: number
  aggregates: RecordAggregate[]
}

export type RecordVersion = {
  revision: number
  operation: 'insert' | 'update' | 'delete' | 'restore'
  data: Record<string, unknown>
  at: string
  by: RecordAuthor | null
  action?: string
  synthetic?: boolean
}

export type RecordHistory = {
  record: AppRecord
  history: RecordVersion[]
  truncated: boolean
  restorable: boolean
}

export type Comment = Gen.Comment
export type CardWithThread = Card & { comments: Comment[] }

export const ws = (workspace: number) => `/api/workspaces/${workspace}`

export type Member = {
  id: number
  email: string
  name: string
  role: 'admin' | 'member'
  joined_at: string
  disabled?: boolean
  deletion_at?: string | null
  two_factor?: boolean
}
export type AuditEntry = {
  id: number
  at: string
  action: string
  actor_id: number | null
  actor_deleted: boolean
  actor_kind: 'user' | 'provisioning'
  target_deleted: boolean
  actor: { name: string; email: string } | null
  target_type: string
  target_id: number | null
  target_user: { name: string; email: string } | null
  target_name: string | null
  details: Record<string, string | number | boolean | string[]>
  client_addr: string | null
}
export type AuditPage = { events: AuditEntry[]; next: string }

export type DeletionBlocker = { workspace_id: number; workspace: string; operator: boolean }
export type DeletionStatus = {
  grace_days: number
  method: 'password' | 'fresh_login'
  two_factor: boolean
  fresh: boolean
  blockers: DeletionBlocker[]
}
export type DeletionReply = Gen.DeletionReply
export type PendingDeletion = Gen.PendingDeletion

export type Invite = { id: number; email: string; role: 'admin' | 'member'; created_at: string; expires_at: string }
export type InviteCreated = Invite & { token: string; email_sent?: boolean }
export type AssistantConsent = Gen.AssistantConsent
export type LoginMethods = Gen.LoginMethods
export type DesktopReturn = Gen.DesktopReturn
export type DesktopAccount = Gen.DesktopAccount
export type TokenCreated = Token & { token: string }
export type SpaceMember = { id: number; email: string; name: string; role: 'editor' | 'viewer'; added_at: string }

export type Token = Gen.Token
export type TokenList = Gen.TokenList
export type FoundAction = Gen.AuthFoundAction
export type FoundGroup = Gen.AuthFoundGroup
export type FoundActionPage = Gen.FoundActionPage
export type FoundSignIn = Gen.AuthFoundSignIn
export type FoundSignInList = Gen.FoundSignInList

export type SkillScope = 'user' | 'space' | 'workspace'
export type Skill = {
  id: number
  scope: SkillScope
  space_id?: number
  name: string
  title: string
  description: string
  body: string
  enabled: boolean
  origin: string
  updated_at: string
}
export type VaultSharedEntry = {
  id: number
  name: string
  version: number
  source: string
  connector: boolean
  answers: boolean
  users: number[]
}
export type VaultSharedList = { keys: VaultSharedEntry[] }
export type VaultCard = { id: string; name: string; purpose: string; where_to_get: string }
export type VaultSaved = { name: string }
export type VaultEntry = { id: number; name: string }
export type VaultList = { keys: VaultEntry[] }
export type SkillList = { skills: Skill[] }
export type FolderSkill = Skill & { folder: string; digest: string }
export type FolderSkillApproval = Gen.FolderSkillApproval
export type FolderSkillApprovalList = Gen.FolderSkillApprovalList

export type AgentPrivateMark = Gen.AgentPrivateMark
export type AgentPrivateMarkList = Gen.AgentPrivateMarkList

export type RoutineNotify = 'always' | 'on_error' | 'agent'
export type RoutineRunState = 'starting' | 'running' | 'done' | 'failed'
export type RoutineRun = {
  id: number
  state: RoutineRunState
  conversation_id: number | null
  error_code: string
  note: string
  refused_class: string
  error_reason: string
  started_at: string
  finished_at: string | null
  waiting: string
  waiting_until: string | null
  continued: { at: string; after: string; refused: boolean }[]
  continue_until: string | null
}
export type RoutineRunReview = Omit<Gen.RoutineRunReview, 'run'> & { run: RoutineRun }
export type RoutineCheckState = 'news' | 'nothing_new' | 'failed' | 'timed_out' | 'unavailable'
export type RoutinePausedReason = '' | 'calls' | 'failures' | 'admin' | 'restore'
export type RoutineCheck = {
  state: RoutineCheckState
  exit: number | null
  log: string
  error_code: string
  at: string
}
export type AdminRoutineCheck = Omit<RoutineCheck, 'log'>
export type RoutineFix = Omit<Gen.RoutineFix, 'last_check' | 'last_run' | 'paused_reason'> & {
  paused_reason: RoutinePausedReason
  last_run: RoutineRun | null
  last_check: RoutineCheck | null
}
export type Routine = Omit<Gen.Routine, 'notify' | 'last_check' | 'last_run' | 'paused_reason'> & {
  notify: RoutineNotify
  paused_reason: RoutinePausedReason
  last_run: RoutineRun | null
  last_check: RoutineCheck | null
}
export type RoutineList = { routines: Routine[] }
export type RoutineCodingAccount = Gen.RoutineCodingAccount
export type RoutineCodingAgent = Gen.RoutineCodingAgent
export type RoutineCodingAgentList = Gen.RoutineCodingAgentList
export type AdminRoutine = Omit<Gen.AdminRoutine, 'last_check' | 'last_run' | 'paused_reason'> & {
  paused_reason: RoutinePausedReason
  last_run: RoutineRun | null
  last_check: AdminRoutineCheck | null
}
export type AdminRoutineList = { routines: AdminRoutine[] }
export type RoutineRuns = { runs: RoutineRun[] }

export type Session = {
  id: string
  browser: string
  os: string
  created_at: string
  last_seen_at: string
  expires_at: string
  current: boolean
}

export type Model = {
  id: string
  name?: string
  context_window?: number
  max_tokens?: number
  reasoning?: boolean
  effort?: boolean
  images?: boolean
}

export type ProviderAccount = {
  id: number
  scope: 'workspace' | 'user'
  provider: string
  name: string
  display_name: string
  kind: string
  base_url: string
  api_key: 'set' | 'not set'
  models: Model[]
  created_at: string
  updated_at: string
}

export type ListedModel = {
  id: string
  name: string
  context_window?: number
  max_tokens?: number
  images?: boolean
}

export type ProviderModelList = Gen.ProviderModelList

export const listedModels = (accounts: string, id: number) => api<ProviderModelList>(`${accounts}/${id}/listed-models`)

export const refreshListedModels = (accounts: string, id: number) =>
  api<ProviderModelList>(`${accounts}/${id}/listed-models`, { method: 'POST' })

export const previewListedModels = (accounts: string, body: { base_url: string; api_key?: string }) =>
  api<ProviderModelList>(`${accounts}/listed-models`, { method: 'POST', body })

export type ProviderCheck = { ok: boolean; error?: string; code?: string; params?: Params; missing?: string[] }

export type Integration = {
  id: number
  provider: string
  kind: string
  name: string
  display_name: string
  mode: 'test' | 'live'
  settings: Record<string, string>
  max_amount_minor?: number
  currencies?: string[]
  secrets: Record<string, string>
  verify_token?: string
  webhook_url: string | null
  webhook_url_changed: boolean
  disabled: boolean
  disabled_at: string | null
  spaces: number[]
  approval_spaces: number[]
  other_spaces: number
  email_replies: boolean
  created_at: string
  updated_at: string
  last_event_at: string | null
}

export type IntegrationProvider = Gen.IntegrationsProviderInfo

export type IntegrationRegistry = Gen.IntegrationRegistry

export type IntegrationCheck = Gen.IntegrationCheck

export type ContractLink = {
  action: string
  action_kind: string
  amount_field: string
  describes: string[]
  describes_id: boolean
  currency?: string
  currency_field?: string
  currency_options?: string[]
  url_field: string
  id_field: string
  when?: Rule
}
export type ContractSet = { field: string; value?: unknown; from?: string }
export type ContractHandler = { event: string; sets: ContractSet[] }
export type ContractRule = { event: string; rule: Rule }
export type ContractWrite = { field: string; values: unknown[]; from: string[] }
export type ContractField = {
  name: string
  type: string
  required?: boolean
  required_when?: Rule
  max_length?: number
  min?: number
  max?: number
  options?: string[]
  format?: string
  editable?: boolean
  max_files?: number
  max_bytes?: number
}
export type ContractTruncate = { field: string; max_length: number }

export type IntegrationContract = {
  version: number
  kind: string
  operations: string[]
  sends: string[]
  currencies: string[]
  events: string[]
  writes: ContractWrite[]
  only_if: ContractRule[]
  links: ContractLink[]
  handlers: ContractHandler[]
  fields: ContractField[]
  truncates?: ContractTruncate[]
  messages?: ContractMessage[]
}

export type ContractMessage = {
  action: string
  action_kind: string
  to_field: string
  channel_field: string
  text_field: string
  max_length: number
  sent_at_field?: string
  when?: Rule
}

export type ApprovalStatus = 'none' | 'requested' | 'approved' | 'rejected' | 'revoked'

export type BoundIntegration = { id: number; name: string; display_name: string; usable: boolean }

export type SlotStatus = {
  slot: string
  kind: string
  contract: IntegrationContract
  contract_hash: string
  status: ApprovalStatus
  approval_id: number | null
  integration: BoundIntegration | null
  live: { contract_hash: string; status: ApprovalStatus; usable: boolean } | null
}
export type IntegrationStatus = { slots: SlotStatus[] }

export type IntegrationApproval = {
  admins_notified?: boolean
  id: number
  app_id: number
  app_name: string
  space_id: number
  space_name: string
  space_kind: string
  slot: string
  kind: string
  contract: IntegrationContract
  contract_hash: string
  status: ApprovalStatus
  live: boolean
  integration: BoundIntegration | null
  space_grant: SpaceGrant
  requested_by: RecordAuthor | null
  requested_at: string
  decided_by: RecordAuthor | null
  decided_at: string | null
}
export type SpaceGrant = 'none' | 'approval' | 'settings'
export type IntegrationApprovalList = { approvals: IntegrationApproval[]; next_cursor: string | null }

export type DataSourceContract = Gen.AppsDataSourceContract

export type DataSourceSlotStatus = {
  slot: string
  kind: string
  contract: DataSourceContract
  contract_hash: string
  status: ApprovalStatus
  approval_id: number | null
}
export type DataSourceStatus = { slots: DataSourceSlotStatus[] }

export type DataSourceApproval = {
  admins_notified?: boolean
  id: number
  app_id: number
  app_name: string
  space_id: number
  space_name: string
  space_kind: string
  slot: string
  kind: string
  contract: DataSourceContract
  contract_hash: string
  status: ApprovalStatus
  requested_by: RecordAuthor | null
  requested_at: string
  decided_by: RecordAuthor | null
  decided_at: string | null
}
export type DataSourceApprovalList = { approvals: DataSourceApproval[] }

export type IntegrationEventState = 'pending' | 'running' | 'applied' | 'ignored' | 'failed'
export type IntegrationEvent = {
  id: number
  kind: string
  source: string
  state: IntegrationEventState
  code?: string
  amount_minor: number
  currency: string
  livemode: boolean
  attempts: number
  occurred_at: string
  received_at: string
  processed_at: string | null
  retriable: boolean
}
export type IntegrationEventList = { events: IntegrationEvent[]; next_before: number }

export type {
  IntegrationsPaymentLinkAttempt as PaymentLinkAttempt,
  IntegrationsPaymentLinkOutcome as PaymentLinkOutcome,
  PaymentLinkOutcomes,
} from './api.gen'

export type SpaceIntegration = Gen.SpaceIntegration

export type SearchSettings = {
  embeddings: { account: number; provider: string; model: string } | null
  documents: number
  pending: number
}

export type ConsentEndpoint = { account: number; provider: string; model: string; base_url: string }
export type Consent = {
  enabled: boolean
  endpoint: ConsentEndpoint | null
  given_by: number | null
  given_at: string | null
}

export type CliName = 'claude' | 'codex' | 'grok' | 'opencode' | 'antigravity'

export type SharedCliName = Exclude<CliName, 'opencode' | 'antigravity'>

export type TermsCliName = Exclude<CliName, 'opencode'>

export type CliLoginState = 'starting' | 'waiting' | 'connected' | 'failed' | 'expired' | 'cancelled'

export type CliLoginReason =
  | 'not_started'
  | 'link_not_recognised'
  | 'cli_refused'
  | 'expired'
  | 'not_signed_in'
  | 'status_unreadable'

export type CliLogin = {
  cli: CliName
  slot?: string
  state: CliLoginState
  url?: string
  url_trusted: boolean
  code?: string
  needs_code: boolean
  message?: string
  reason?: CliLoginReason
  started_at: string
}

export type CliLimit = {
  observed_at?: string
  plan?: string
  window: string
  used_percent?: number
  window_minutes?: number
  resets_at?: string
  status?: string
  detail?: string
}

export type CliAccount = {
  selection?: string
  id: string
  cli: CliName
  slot: number
  label: string
  name: string
  available: boolean
  state: 'connected' | 'reconnect' | 'disconnected'
  auth_method: string
  limits: CliLimit[]
  limits_at: string | null
  login: CliLogin | null
  node_id: number | null
  node_name: string
  node_online: boolean
}

export type CliAccounts = {
  enabled: boolean
  mode: string
  reason?: string
  reason_code?: string
  accounts: CliAccount[]
}

export const CLI_ACCOUNTS = '/api/me/cli-accounts'

export type SharedCliAccount = {
  id: number
  cli: CliName
  name: string
  label: string
  base_url: string
  model: string
  api_key: 'set'
  limits: CliLimit[]
  limits_at: string | null
  created_at: string
}

export type CliAccountMode = 'own_else_shared' | 'own' | 'shared'

export type SharedCliAccounts = {
  enabled: boolean
  reason?: string
  reason_code?: string
  mode: CliAccountMode
  default_mode: CliAccountMode
  accounts: SharedCliAccount[]
}

export type CliMemberModes = {
  default_mode: CliAccountMode
  members: { user_id: number; name: string; email: string; mode: CliAccountMode | null }[]
}

export type QueueCli = {
  connected?: boolean
  limits?: CliLimit[]
  kind: 'own' | 'shared'
  id: string
  cli: CliName
  title: string
  label?: string
  number?: number
  workspace?: number
  workspace_name?: string
  limited: boolean
  limited_until?: string
}

export type QueueModel = {
  kind: 'model'
  id: string
  cli: ''
  model_id: string
  title: string
  limited: boolean
  limited_until?: string
}

export type QueueAccount = QueueCli | QueueModel

export type CliSwitching = { enabled: boolean; wait_for_limit: boolean; queue: QueueAccount[]; available: QueueCli[] }

export const CLI_SWITCHING = '/api/me/cli-switching'

export const MAX_CLI_ACCOUNTS = 9

export function cliAccountFor(accounts: CliAccount[], cli: CliName): CliAccount | undefined {
  const mine = accounts.filter((a) => a.cli === cli)
  return mine.find((a) => a.state === 'connected') ?? mine[0]
}

export function cliAccountTitle(a: Pick<CliAccount, 'name' | 'label' | 'slot'>): string {
  if (a.label) return t('settings.cliAccounts.accountLabeled', { name: a.name, label: a.label })
  return a.slot > 1 ? t('settings.cliAccounts.accountNumber', { name: a.name, number: a.slot }) : a.name
}

export const CLI_PRODUCTS: Record<CliName, string> = {
  claude: 'Claude Code',
  codex: 'Codex',
  grok: 'Grok Build',
  opencode: 'OpenCode',
  antigravity: 'Antigravity',
}

export const isCliName = (v: unknown): v is CliName =>
  v === 'claude' || v === 'codex' || v === 'grok' || v === 'opencode' || v === 'antigravity'

export function cliOfProvider(provider: string | undefined): CliName | null {
  const name = provider?.startsWith('cli-') ? provider.slice(4) : null
  return isCliName(name) ? name : null
}

export type Credit = Gen.DictationCredit

export type DictationAddon = Gen.DictationAddonReply

export type LocalModelState = 'unavailable' | 'not_downloaded' | 'downloading' | 'ready' | 'failed'

export type DictationStatus = Omit<Gen.DictationStatus, 'local'> & {
  local:
    | (Omit<Gen.DictationLocalReply, 'state' | 'error_params'> & { state: LocalModelState; error_params?: Params })
    | null
}

export const dictationPath = (workspace: number) => `${ws(workspace)}/dictation`

export type BackupHealth = 'none' | 'pending' | 'ok' | 'incomplete' | 'failing' | 'late'
export type BackupStatus = {
  health: BackupHealth
  reported_at?: string
  attempt_deadline?: string
  at?: string
  every_seconds?: number
  retries?: number
  retry_every_seconds?: number
  last_success?: string
  last_snapshot?: string
  last_duration_seconds?: number
  last_bytes?: number
  last_added_bytes?: number
  last_attempt?: string
  last_error?: string
  last_error_at?: string
  next_attempt?: string
  due_by?: string
  damaged_repositories?: string[]
  removals_log_problem?: string
}

export const backupPath = (workspace: number) => `${ws(workspace)}/backup`

export type UpdateRun = {
  at?: string
  finished?: string
  result: string
  from?: string
  to?: string
  code?: string
  backed_up?: boolean
  requested?: boolean
}
export type UpdateStatus = Gen.UpdateReport
export type UpdateAvailable = {
  version: string
  sha?: string
  published?: string
  manual_upgrade: boolean
  repo?: string
}
export type UpdateRequested = Gen.UpdateRequested

export const updatesPath = (workspace: number) => `${ws(workspace)}/updates`

export type AgentPolicy = Gen.AgentPolicy
export type AgentPolicyChanged = Gen.AgentPolicyChanged
export type AgentPolicySpaces = Gen.AgentPolicySpaces
export type AgentPolicyGroup = Gen.AgentPolicyGroup
export type AgentPolicyGroups = Gen.AgentPolicyGroups
export type AgentActivity = Gen.AgentActivity
export type AgentActivityMember = Gen.AgentactivityMember
export type AgentActivityDay = Gen.AgentactivityDay
export type AgentActivityApprovalCount = Gen.AgentactivityApprovalCount
export type AgentActivitySettings = Gen.AgentActivitySettings
export type AgentActivityMine = Gen.AgentActivityMine
export type AgentActivityNotice = Gen.AgentActivityNotice
export type OffboardingReport = Gen.OffboardingReport
export type OffboardingAppSchedule = Gen.OffboardingAppSchedule
export const offboardingPath = (workspace: number, member: number) =>
  `${ws(workspace)}/members/${member}/offboarding/view`
export type AgentActivityCloudFileCount = Gen.AgentactivityCloudFileCount
export const AGENT_TOOL_CLASSES = ['read', 'write', 'destructive', 'external', 'browser', 'computer'] as const
export const AGENT_APPROVAL_CLASSES = ['write', 'destructive', 'external', 'browser', 'computer'] as const

export const agentPolicyPath = (workspace: number) => `${ws(workspace)}/agent-policy`
export const agentActivityViewPath = (workspace: number) => `${ws(workspace)}/agent-activity/view`
export const agentActivitySettingsPath = (workspace: number) => `${ws(workspace)}/agent-activity/settings`
export const agentActivityMinePath = (workspace: number) => `${ws(workspace)}/agent-activity/me`
export const agentActivityNoticePath = (workspace: number) => `${ws(workspace)}/agent-activity/notice`

export type LegalHold = Gen.LegalHold
export type LegalHoldList = Gen.LegalHoldList
export type LegalHoldReleasePreview = Gen.LegalHoldReleasePreview

export const legalHoldsPath = (workspace: number) => `${ws(workspace)}/legal-holds`
export type SpaceRetention = Gen.SpaceRetention
export type SpaceRetentionPreview = Gen.SpaceRetentionPreview
export const spaceRetentionPath = (workspace: number, space: number) => `${ws(workspace)}/spaces/${space}/retention`
export type AuditRetention = Gen.AuditRetention
export type AuditRetentionPreview = Gen.AuditRetentionPreview
export const auditRetentionPath = (workspace: number) => `${ws(workspace)}/audit-retention`

export type StarterPackLocale = 'en' | 'pt-BR'
export type StarterPackList = Gen.StarterPackList
export type StarterPackSummary = Gen.StarterpacksPackSummary
export type StarterPackPlan = Gen.StarterPackPlan
export type StarterPackItem = Gen.StarterpacksItem
export type StarterPackResult = Gen.StarterPackResult
export type StarterPackItemResult = Gen.StarterpacksItemResult

export const starterPacksPath = (workspace: number) => `${ws(workspace)}/starter-packs`

export const listStarterPacks = (workspace: number, locale: StarterPackLocale) =>
  api<StarterPackList>(`${starterPacksPath(workspace)}?locale=${encodeURIComponent(locale)}`)

export const previewStarterPack = (workspace: number, pack: string, locale: StarterPackLocale, selected: string[]) =>
  api<StarterPackPlan>(`${starterPacksPath(workspace)}/${encodeURIComponent(pack)}/preview`, {
    method: 'POST',
    body: { locale, selected },
  })

export const applyStarterPack = (
  workspace: number,
  pack: string,
  locale: StarterPackLocale,
  selected: string[],
  digest: string,
) =>
  api<StarterPackResult>(`${starterPacksPath(workspace)}/${encodeURIComponent(pack)}/apply`, {
    method: 'POST',
    body: { locale, selected, digest },
  })

export type CapacityState = 'measured' | 'stale' | 'unavailable' | 'not_measured'
export type CapacityFigure = {
  state: CapacityState
  bytes: number | null
  count: number | null
  measured_at: string | null
}
export type CapacityFilesystem = {
  total: CapacityFigure
  used: CapacityFigure
  free: CapacityFigure
  available: CapacityFigure
  low_space: boolean
}
export type CapacityLibrary = {
  scope: string
  versioned: CapacityFigure
  unversioned: CapacityFigure
  photos: CapacityFigure
  total: CapacityFigure
}
export type CapacityHostReportState = 'current' | 'stale' | 'missing' | 'invalid' | 'unavailable'
export type CapacityHostReport = {
  state: CapacityHostReportState
  collected_at: string | null
}
export type CapacityArchiveFilesystem = {
  total: CapacityFigure
  available: CapacityFigure
  low_space: boolean
}
export type CapacityRestoreDrillResult =
  | 'passed'
  | 'no_snapshot'
  | 'restore_failed'
  | 'verify_failed'
  | 'not_healthy'
  | 'no_owner'
  | 'cleanup_failed'
  | 'interrupted'
export type CapacityRestoreDrill = {
  state: CapacityHostReportState
  collected_at: string | null
  result: CapacityRestoreDrillResult | null
  duration_ms: number | null
  snapshot_age_seconds: number | null
  bytes: number | null
}
export type CapacityHost = {
  report: CapacityHostReport
  update_archives: CapacityFigure
  unfinished_archives: CapacityFigure
  archive_filesystem: CapacityArchiveFilesystem
  images: CapacityFigure
  backup_host: CapacityFigure
  restore_drill: CapacityRestoreDrill
}
export type CapacityReport = {
  warning_percent: number
  filesystem: CapacityFilesystem
  library: CapacityLibrary
  host: CapacityHost
}
export const capacityPath = (workspace: number) => `${ws(workspace)}/capacity`
export const capacityLoadPath = (workspace: number) => `${ws(workspace)}/capacity/load`

export type LoadReport = Gen.LoadReport
export type LoadRoute = Gen.LoadstatsRoute
export type LoadBucket = Gen.LoadstatsBucket
export type LoadQueue = Gen.LoadstatsQueue
export type LoadQueues = Gen.LoadstatsQueues
export type LoadBackup = Gen.LoadstatsBackup

export type UsagePrice = {
  engine: string
  model: string
  input: string | null
  output: string | null
  cache_read: string | null
  cache_write: string | null
}
export type UsagePriceVersion = {
  version: number
  currency: string
  effective_from: string
  created_at: string
  models: number
}
export type UsagePrices = {
  version: number
  currency: string
  effective_from: string
  created_at: string
  prices: UsagePrice[]
  history: UsagePriceVersion[]
  defaults: UsageDefaultPrices
}
export type UsageDefaultPrices = {
  currency: string
  checked: string
  prices: UsagePrice[]
}
export type UsagePricesChange = {
  version: number
  currency: string
  effective_from: string
  prices: UsagePrice[]
}
export type UsagePriceSource = 'workspace' | 'default'
export type UsageUnpricedReason = 'unknown_model' | 'unpriced_model' | 'unreported_count'
export type UsageEstimatePerson = {
  user_id: number | null
  name: string
  member: boolean
  month: string
  estimated_cost: string
  priced_rows: number
  priced_turns: number
  unpriced_rows: number
  unpriced_turns: number
}
export type UsageUnpricedGroup = {
  engine: string
  model: string | null
  reason: UsageUnpricedReason
  rows: number
  turns: number
}
export type UsagePricedGroup = {
  engine: string
  model: string
  price_source: UsagePriceSource
  rows: number
  turns: number
  estimated_cost: string
}
export type UsageEstimate = {
  currency: string
  from: string
  to: string
  estimated_cost: string
  priced_rows: number
  priced_turns: number
  default_rows: number
  unpriced_rows: number
  unpriced_turns: number
  people: UsageEstimatePerson[]
  priced: UsagePricedGroup[]
  unpriced: UsageUnpricedGroup[]
}
export const usagePricesPath = (workspace: number) => `${ws(workspace)}/usage-prices`

export type UsageInvoiceFigure = { amount: string; currency: string; updated_at: string }
export type UsageInvoiceRow = {
  month: string
  engine: string
  invoice: UsageInvoiceFigure | null
  estimated_cost: string
  lower_bound: boolean
  difference: string | null
  currency_mismatch: boolean
  priced_turns: number
  unpriced_turns: number
  default_priced_turns: number
  unknown_funding_turns: number
}
export type UsageInvoiceReport = { currency: string; from: string; to: string; rows: UsageInvoiceRow[] }
export type UsageInvoiceChange = { amount: string }
export const usageInvoicesPath = (workspace: number) => `${ws(workspace)}/usage-invoices`
export type AdoptionSettings = { min_group_size: number; version: number }
export type AdoptionSettingsChanged = { error: string; code: string; current: AdoptionSettings }
export const adoptionSettingsPath = (workspace: number) => `${ws(workspace)}/adoption/settings`
export type AdoptionFigureStatus = 'shown' | 'suppressed' | 'unreported'
export type AdoptionFigure = { status: AdoptionFigureStatus; value: number | null }
export type AdoptionFigures = {
  members: AdoptionFigure
  agent_users: AdoptionFigure
  turns: AdoptionFigure
  input_tokens: AdoptionFigure
  output_tokens: AdoptionFigure
}
export type AdoptionMade = { total: AdoptionFigure; by_agent: AdoptionFigure; by_person: AdoptionFigure }
export type AdoptionMadeFigures = { apps: AdoptionMade; cards: AdoptionMade }
export type AdoptionStarted = {
  total: AdoptionFigure
  manual: AdoptionFigure
  app: AdoptionFigure
  routine: AdoptionFigure
}
export type AdoptionOverviewFigures = {
  usage: AdoptionFigures
  created: AdoptionMadeFigures
  conversations: AdoptionStarted
}
export type AdoptionOverviewGroup = {
  position: number
  status: 'shown' | 'suppressed'
  name: string | null
  usage: AdoptionFigures | null
  created: AdoptionMadeFigures | null
}
export type AdoptionReport = {
  from: string
  to: string
  min_group: number
  suppressed: boolean
  workspace: AdoptionOverviewFigures | null
  groups: AdoptionOverviewGroup[]
}
export const adoptionReportPath = (workspace: number) => `${ws(workspace)}/adoption/report`
export const adoptionExportPath = (workspace: number) => `${ws(workspace)}/adoption/report/export`
export type AdoptionExportFormat = 'json' | 'csv'
export type LinkPreview = Gen.LinkPreview
export const linkPreviewPath = (workspace: number, url: string) =>
  `${ws(workspace)}/link-preview?url=${encodeURIComponent(url)}`
export const linkPreviewImagePath = (workspace: number, url: string) =>
  `${ws(workspace)}/link-preview/image?url=${encodeURIComponent(url)}`
export type UploadScanMode = 'off' | 'warn' | 'block'
export type UploadScanSetting = { mode: UploadScanMode; kinds: string[] | null }
export type SecretFinding = { kind: string; line: number }
export const uploadScanPath = (workspace: number) => `${ws(workspace)}/upload-scan`

export type BudgetPerson = {
  user_id: number
  name: string
  cap: string | null
  unlimited: boolean
  effective_cap: string | null
  spent: string
  priced_turns: number
  unpriced_turns: number
  cap_source: string
  cap_group: { id: number; name: string } | null
}
export type BudgetOverview = {
  currency: string
  month: string
  resets: string
  default: string | null
  people: BudgetPerson[]
  truncated: boolean
}
export type BudgetMine = {
  currency: string
  month: string
  resets: string
  cap: string | null
  spent: string
  remaining: string | null
  priced_turns: number
  unpriced_turns: number
  cap_source: string
}
export type BudgetGroupCap = {
  id: number
  name: string
  members: number
  cap: string | null
}
export type BudgetGroupCaps = {
  currency: string
  groups: BudgetGroupCap[]
}
export type BudgetChange = { amount: string } | { unlimited: true }
export const budgetsPath = (workspace: number) => `${ws(workspace)}/budgets`

export type WorkspaceDirectoryDeletion = {
  state: SpaceDeletionState
  purge_after: string
  purge_blocked: string | null
  purge_checked_at: string | null
}
export type WorkspaceDirectoryEntry = {
  id: number
  name: string
  created_at: string
  is_setup: boolean
  members: number
  shared_spaces: number
  deletion: WorkspaceDirectoryDeletion | null
}
export type WorkspaceDirectory = {
  workspaces: WorkspaceDirectoryEntry[]
}
export const workspaceDirectoryPath = (workspace: number) => `${ws(workspace)}/workspace-directory`

export type OrganizationDefaultValues = Gen.AuthOrganizationDefaults
export type OrganizationWorkspace = { id: number; name: string; in_organization: boolean }
export type OrganizationAdmin = { user_id: number; name: string; email: string; granted_at: string }
export type OrganizationState = {
  organization: { id: number; name: string; created_at: string } | null
  defaults: OrganizationDefaultValues | null
  workspaces: OrganizationWorkspace[]
  admins: OrganizationAdmin[]
}
export type OrganizationView = {
  organization: { id: number; name: string; created_at: string }
  workspaces: { id: number; name: string; members: number }[]
}
export type OrganizationMembers = { members: Member[] }
export const organizationPath = (workspace: number) => `${ws(workspace)}/organization`

export type LocalmodelInfo = Gen.LocalmodelInfo

export type ServerSetting = {
  name: string
  flag?: string
  env?: string
  group: string
  value: string
  source: string
  host_source?: string
  secret: boolean
  editable: boolean
  restart_required: boolean
  pending_restart: boolean
  saved_ignored: boolean
  guarded: boolean
  default?: string
  install?: string
  models?: LocalmodelInfo[]
  other_hosts?: string[]
}
export type ServerSettings = Gen.ServerSettings
export type ServerRestartStarted = Gen.ServerRestartStarted
export type ServerSettingsSave = {
  changes: { name: string; value: string | null; expected?: string }[]
  password?: string
  code?: string
  confirm?: string
  confirm_address?: string
  receipts?: SettingsReceipt[]
}
export type MailTestResult = { sent_to: string }
export type ServerSettingsProxyPreview = Gen.ServerSettingsProxyPreview

export type SSOProviderInfo = {
  id: string
  name: string
  issuer: string
  client_id: string
  scopes: string[]
  trust_email: boolean
  client_secret: string
  callback_url: string
  active: boolean
  revision: string
}
export type SSOProviderList = Gen.SSOProviderList

export const serverSettingsPath = (workspace: number) => `${ws(workspace)}/server-settings`
export const serverSettingsImpactPath = (workspace: number) => `${serverSettingsPath(workspace)}/impact`
export const proxyPreviewPath = (workspace: number) => `${serverSettingsPath(workspace)}/preview/trusted-proxies`
export const ssoProvidersPath = (workspace: number) => `${serverSettingsPath(workspace)}/sso-providers`

export type SSOProviderSave = {
  name: string
  issuer: string
  client_id: string
  client_secret?: string
  scopes?: string[]
  trust_email: boolean
  password: string
  code?: string
  revision?: string
}

export type ServerSettingsImpact = {
  settings: { name: string; value: string }[]
  over: { setting: string; unit: 'workspaces' | 'private_spaces' | 'spaces'; count: number; of: number }[]
  receipts: SettingsReceipt[]
  removals: {
    setting: string
    unit: 'audit_events' | 'app_records' | 'accounts' | 'sessions' | 'access_tokens'
    count: number
  }[]
}
export type SettingsReceipt = { setting: string; count: number; receipt: string }

export type CLIWorkerStatus = Gen.CLIWorkerStatus
export type CLIWorkerTurns = Omit<Gen.CLIWorkerTurns, 'worker'> & { worker: 'answers' | 'away' | 'unknown' }
export type CLIWorkerTurnsGone = Gen.CLIWorkerTurnsGone
export const terminalsPath = (workspace: number) => `${ws(workspace)}/terminals`
export function terminalSocket(workspace: number): WebSocket {
  return liveSocket(`${terminalsPath(workspace)}/live`)
}
export function liveSocket(path: string, protocols?: string[]): WebSocket {
  const url = new URL(path, window.location.href)
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
  return new WebSocket(url, protocols)
}
export const computerPath = (node: number) => `/api/me/nodes/${node}`
export const computerTerminalsPath = (node: number) => `${computerPath(node)}/terminals`
export const LOCAL_TERMINALS = '/api/me/local-terminals'
export const cliWorkerPath = (workspace: number) => `${ws(workspace)}/cli-worker`
export const cliWorkerTurnsPath = (workspace: number) => `${cliWorkerPath(workspace)}/turns`
export const updateRequestPath = (workspace: number) => `${ws(workspace)}/updates/request`

export type StorageLimits = { workspace: number; user: number }
export type SpaceUsage = {
  id: number
  kind: 'private' | 'shared'
  name: string
  owner?: { id: number; name: string; email: string }
  knowledge_versioned: number
  knowledge_unversioned: number
  attachments: number
  records: number
  total: number
  limit: number
}
export type StorageSource = 'server' | 'organization'
export type StorageSources = { workspace: StorageSource; user: StorageSource }
export type StorageReport = {
  quota: StorageLimits
  quota_sources: StorageSources
  total: number
  spaces: SpaceUsage[]
}
export type MyStorage = { quota: StorageLimits; quota_sources: StorageSources; space: SpaceUsage | null }
export const usagePath = (workspace: number) => `${ws(workspace)}/usage`

export const exportPath = (workspace: number) => `${ws(workspace)}/export`

export type ExportStarted = Gen.ExportStarted

export const exportAllPath = '/api/me/export'

export const workspaceExportPath = (workspace: number) => `${ws(workspace)}/export/workspace`

export type MailStatus =
  | { configured: false; sends_links?: boolean }
  | {
      configured: true
      sends_links?: boolean
      host: string
      port: number
      security: 'starttls' | 'tls' | 'none'
      from: string
      password: 'set' | 'not set'
    }

export const mailPath = (workspace: number) => `${ws(workspace)}/mail`

export type Publication = Gen.PublishPublication
export type PublishRequest = Gen.PublishRequest
export type PublicationUpdate = Gen.PublicationUpdate
export type PublicationCreated = Gen.PublicationCreated
export type PublicationList = Gen.PublicationList
export type WorkspacePublications = {
  public_links: 'on' | 'off'
  available: boolean
  public_form_daily_cap: number
  publications: Publication[]
}

export const PUBLIC_FORM_DAILY_CAP = { min: 1, max: 10000 } as const
export type PublicFormField = {
  name: string
  type: string
  required: boolean
  max_length?: number
  min?: number
  max?: number
  options?: string[]
  option_labels?: Record<string, string>
}
export type PublicFormView = { root: string; revision: number; components: unknown[]; fields: PublicFormField[] }
export type PublicFormList = Gen.PublicFormList
export type FormSubmission = { revision: number; values: Record<string, unknown>; website: string }
export type PublicPage = Gen.PublicPage

export const publicationsPath = (workspace: number) => `${ws(workspace)}/publications`

export async function readPublicBranding(): Promise<Gen.Branding> {
  const response = await fetch('/api/branding', { credentials: 'omit' })
  if (!response.ok) throw new Error()
  return response.json()
}

export const readPublicPage = (token: string, signal: AbortSignal): Promise<Response> =>
  fetch(`/api/public/p/${encodeURIComponent(token)}`, {
    cache: 'no-store',
    credentials: token.startsWith('chat.') ? 'omit' : 'same-origin',
    referrerPolicy: 'no-referrer',
    headers: { Accept: 'application/json' },
    signal,
  })

export const submitPublicForm = (token: string, body: FormSubmission, signal: AbortSignal): Promise<Response> =>
  fetch(`/api/public/p/${encodeURIComponent(token)}/submit`, {
    method: 'POST',
    credentials: 'same-origin',
    referrerPolicy: 'no-referrer',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    signal,
  })

export const unlockPublicPage = (token: string, password: string): Promise<Response> =>
  fetch(`/api/public/p/${encodeURIComponent(token)}/unlock`, {
    method: 'POST',
    credentials: 'same-origin',
    referrerPolicy: 'no-referrer',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password }),
  })

export type BrowserKind = 'personal' | 'testing'
export type BrowserTab = { id: string; title: string; url: string; agent: boolean }
export type BrowserState = {
  available: boolean
  running: boolean
  live: boolean
  stops_at?: string
  routed?: boolean
  tabs?: BrowserTab[]
  reason?: string
  detail?: string
}
export type BrowserLocation = Gen.BrowserLocation
export type BrowserRouteStatus = Gen.BrowserRouteStatus
export type BrowserStatus = {
  enabled: boolean
  reason?: string
  reason_code?: string
  browsers: Partial<Record<BrowserKind, BrowserState>> | null
  location?: BrowserLocation
  route?: BrowserRouteStatus
}
export const BROWSER = '/api/me/browser'

export type {
  DirectoryStarted,
  DirectoryStatus,
  RemovalPreview,
  RemovedVersions,
  SCIMMappings as ScimMappings,
  ScimTokenIssued,
  ScimTokenStatus,
  SpeechStatus,
} from './api.gen'
export const speechPath = (workspace: number) => `${ws(workspace)}/speech`
