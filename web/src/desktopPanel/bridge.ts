export type ClientState = 'stopped' | 'running' | 'stopping' | 'failed'

export interface RunningItem {
  kind: string
  name: string
  since: number
}

export const UPDATE_STATES = [
  'unsupported',
  'unchecked',
  'none',
  'current',
  'checking',
  'downloading',
  'waiting',
  'ready',
  'installing',
  'manual',
  'failed',
] as const

export const UPDATE_REASONS = [
  'unreachable',
  'signature',
  'manifest',
  'expired',
  'major_version',
  'protocol',
  'download',
  'disk',
  'package_invalid',
  'translocated',
  'disk_image',
  'not_writable',
  'deb',
  'tool_failed',
  'work',
  'transfer',
  'jobs',
  'window',
  'refuses_work',
  'install_failed',
  'files_busy',
  'not_healthy',
  'interrupted',
  'cut_off',
  'restore_failed',
] as const

export interface Update {
  version: string
  available: string
  state: (typeof UPDATE_STATES)[number]
  reason: (typeof UPDATE_REASONS)[number] | ''
  auto: boolean
  restarted: boolean
  unread: boolean
  command: string
}

export const WHOSE = ['unasked', 'asking', 'valid', 'refused', 'unsupported', 'pairing_off', 'failed'] as const

export interface Overview {
  server: string
  paired: boolean
  client: ClientState
  tunnel: string
  problem: string
  log: string[]
  pending: string
  offer: number
  folders: number
  whose: (typeof WHOSE)[number] | ''
  account: string
  failure: string
  activity: { paused: boolean; running: RunningItem[] } | null
  refuses: string
  update: Update
}

export interface Folder {
  id: string
  label: string
  path: string
  write: boolean
}

export interface Check {
  id: string
  status: string
  what: string
  note: string
  fix: string
}

export interface CheckResult {
  ok: boolean
  checks: Check[]
}

export interface Setting {
  key: string
  value: string
}

export interface SignIn {
  cli: string
  installed: boolean
  state: 'signed_in' | 'signed_out' | 'unknown'
}

export type Service = 'none' | 'user' | 'protected'

export interface ServiceStatus {
  state: Service
  active: boolean
}

export const AGENT_NAMES = { claude: 'Claude Code', codex: 'Codex' } as const

export const AGENT_STATES = [
  'missing',
  'script',
  'unread',
  'absent',
  'elsewhere',
  'added',
  'signed_out',
  'signed_in',
] as const

export interface LocalAgent {
  agent: keyof typeof AGENT_NAMES
  state: (typeof AGENT_STATES)[number]
  found: string
  mark: string
  file: string
  connect: string[]
  remove: string[]
}

export interface LocalAgents {
  server: string
  offer: 'ready' | 'none' | 'unreachable' | 'no_server'
  agents: LocalAgent[]
}

export const SUDO_STATES = ['none', 'new', 'changed', 'accepted', 'refused', 'unchecked'] as const

export interface SudoRules {
  state: (typeof SUDO_STATES)[number]
  list: string
  rules: string[]
  defaults: string[]
  docker: boolean
  reasons: string[]
}

export interface LocalModel {
  on: boolean
  program: string
  address: string
  key: boolean
  context: number
  tools: boolean
  images: boolean
}

export type LocalModelChoice = Omit<LocalModel, 'on' | 'key'> & { key: string }

export const MODEL_CHECKS = ['answers', 'off', 'unreachable', 'key', 'slow', 'failed'] as const

export interface LocalModelCheck {
  state: (typeof MODEL_CHECKS)[number]
  models: number
}

export interface Bridge {
  overview(): Promise<Overview>
  setServer(address: string): Promise<void>
  pairingOff(address: string): Promise<boolean>
  openTaskto(): Promise<void>
  openServer(address: string): Promise<void>
  start(): Promise<void>
  stop(agreed: boolean): Promise<void>
  setPaused(paused: boolean): Promise<void>
  pair(server: string, code: string): Promise<string>
  acceptPairing(offer: number): Promise<string>
  dismissPairing(offer: number): Promise<void>
  askWhose(offer: number): Promise<void>
  folders(): Promise<Folder[]>
  chooseFolder(): Promise<string>
  addFolder(path: string, write: boolean): Promise<void>
  removeFolder(id: string): Promise<void>
  terminal(): Promise<boolean>
  setTerminal(on: boolean): Promise<void>
  localModel(): Promise<LocalModel>
  checkLocalModel(): Promise<LocalModelCheck>
  setLocalModel(choice: LocalModelChoice): Promise<void>
  turnOffLocalModel(): Promise<void>
  checks(): Promise<CheckResult>
  settings(): Promise<Setting[]>
  setSetting(key: string, value: string): Promise<void>
  signIns(): Promise<SignIn[]>
  agents(): Promise<LocalAgents>
  connectAgent(agent: string, server: string, mark: string): Promise<void>
  removeAgent(agent: string, server: string, mark: string): Promise<void>
  cancelAgent(): Promise<void>
  sudoRules(): Promise<SudoRules>
  acceptSudoRules(list: string, agreed: boolean): Promise<void>
  service(): Promise<ServiceStatus>
  moveFromService(): Promise<void>
  hasTray(): Promise<boolean>
  checkForUpdates(): Promise<void>
  restartToUpdate(): Promise<void>
  setAutoUpdates(on: boolean): Promise<void>
  openRelease(): Promise<void>
  quit(): Promise<void>
}

export type Call = (method: string, ...args: unknown[]) => Promise<unknown>

export class UnexpectedReply extends Error {
  constructor() {
    super('unexpected_reply')
    this.name = 'UnexpectedReply'
  }
}

type Fields = Record<string, unknown>

function fields(value: unknown): Fields {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) throw new UnexpectedReply()
  return value as Fields
}

function list<T>(value: unknown, read: (item: unknown) => T): T[] {
  if (value === null) return []
  if (!Array.isArray(value)) throw new UnexpectedReply()
  return value.map(read)
}

function text(value: unknown): string {
  if (typeof value !== 'string') throw new UnexpectedReply()
  return value
}

const optionalText = (value: unknown) => (value === undefined || value === null ? '' : text(value))

function flag(value: unknown): boolean {
  if (typeof value !== 'boolean') throw new UnexpectedReply()
  return value
}

function count(value: unknown): number {
  if (typeof value !== 'number') throw new UnexpectedReply()
  return value
}

function oneOf<T extends string>(value: unknown, words: readonly T[]): T {
  const found = words.find((word) => word === value)
  if (found === undefined) throw new UnexpectedReply()
  return found
}

const running = (value: unknown): RunningItem => {
  const item = fields(value)
  return {
    kind: text(item.kind),
    name: optionalText(item.name),
    since: item.since === undefined ? 0 : count(item.since),
  }
}

const update = (value: unknown): Update => {
  const found = fields(value)
  return {
    version: text(found.version),
    available: text(found.available),
    state: oneOf(found.state, UPDATE_STATES),
    reason: found.reason === '' ? '' : oneOf(found.reason, UPDATE_REASONS),
    auto: flag(found.auto),
    restarted: flag(found.restarted),
    unread: flag(found.unread),
    command: text(found.command),
  }
}

const overview = (value: unknown): Overview => {
  const view = fields(value)
  const activity = view.activity ? fields(view.activity) : null
  return {
    server: text(view.server),
    paired: flag(view.paired),
    client: oneOf(view.client, ['stopped', 'running', 'stopping', 'failed']),
    tunnel: text(view.tunnel),
    problem: text(view.problem),
    log: list(view.log, text),
    pending: text(view.pending),
    offer: count(view.offer),
    folders: count(view.folders),
    whose: view.whose === '' ? '' : oneOf(view.whose, WHOSE),
    account: text(view.account),
    failure: text(view.failure),
    activity: activity && { paused: flag(activity.paused), running: list(activity.running, running) },
    refuses: text(view.refuses),
    update: update(view.update),
  }
}

const service = (value: unknown): ServiceStatus => {
  const found = fields(value)
  return {
    state: oneOf(found.state, ['none', 'user', 'protected']),
    active: flag(found.active),
  }
}

const phrase = (value: unknown) => {
  const found = text(fields(value).phrase)
  if (!found) throw new Error('phrase_missing')
  return found
}

const folder = (value: unknown): Folder => {
  const item = fields(value)
  return {
    id: text(item.id),
    label: text(item.label),
    path: text(item.path),
    write: text(item.mode) !== 'read-only',
  }
}

const check = (value: unknown): Check => {
  const item = fields(value)
  return {
    id: text(item.id),
    status: text(item.status),
    what: text(item.what),
    note: optionalText(item.note),
    fix: optionalText(item.fix),
  }
}

const setting = (value: unknown): Setting => {
  const item = fields(value)
  return { key: text(item.key), value: text(item.value) }
}

const signIn = (value: unknown): SignIn => {
  const item = fields(value)
  return {
    cli: text(item.cli),
    installed: flag(item.installed),
    state: oneOf(item.state, ['signed_in', 'signed_out', 'unknown']),
  }
}

const localAgent = (value: unknown): LocalAgent => {
  const item = fields(value)
  return {
    agent: oneOf(item.agent, ['claude', 'codex']),
    state: oneOf(item.state, AGENT_STATES),
    found: text(item.found),
    mark: text(item.mark),
    file: text(item.file),
    connect: list(item.connect, text),
    remove: list(item.remove, text),
  }
}

const localAgents = (value: unknown): LocalAgents => {
  const found = fields(value)
  return {
    server: text(found.server),
    offer: oneOf(found.offer, ['ready', 'none', 'unreachable', 'no_server']),
    agents: list(found.agents, localAgent),
  }
}

const sudoRules = (value: unknown): SudoRules => {
  const found = fields(value)
  return {
    state: oneOf(found.state, SUDO_STATES),
    list: text(found.list),
    rules: list(found.rules, text),
    defaults: list(found.defaults, text),
    docker: flag(found.docker),
    reasons: list(found.reasons, text),
  }
}

const localModel = (value: unknown): LocalModel => {
  const found = fields(value)
  return {
    on: flag(found.on),
    program: text(found.program),
    address: text(found.address),
    key: flag(found.key),
    context: count(found.context ?? 0),
    tools: flag(found.tools ?? false),
    images: flag(found.images ?? false),
  }
}

const localModelCheck = (value: unknown): LocalModelCheck => {
  const found = fields(value)
  return { state: oneOf(found.state, MODEL_CHECKS), models: count(found.models) }
}

export function bridgeOver(call: Call): Bridge {
  const done = async (method: string, ...args: unknown[]) => {
    await call(method, ...args)
  }
  return {
    overview: async () => overview(await call('Overview')),
    setServer: (address) => done('SetServer', address),
    pairingOff: async (address) => flag(await call('PairingOff', address)),
    openTaskto: () => done('OpenTaskto'),
    openServer: (address) => done('OpenServer', address),
    start: () => done('Start'),
    stop: (agreed) => done('Stop', agreed),
    setPaused: (paused) => done('SetPaused', paused),
    pair: async (server, code) => phrase(await call('Pair', server, code)),
    acceptPairing: async (offer) => phrase(await call('AcceptPairing', offer)),
    dismissPairing: (offer) => done('DismissPairing', offer),
    askWhose: (offer) => done('AskWhose', offer),
    folders: async () => list(await call('Folders'), folder),
    chooseFolder: async () => text(await call('ChooseFolder')),
    addFolder: (path, write) => done('AddFolder', path, write),
    removeFolder: (id) => done('RemoveFolder', id),
    terminal: async () => flag(fields(await call('Terminal')).on),
    setTerminal: (on) => done('SetTerminal', on),
    localModel: async () => localModel(await call('LocalModel')),
    checkLocalModel: async () => localModelCheck(await call('CheckLocalModel')),
    setLocalModel: ({ program, address, key, context, tools, images }) =>
      done('SetLocalModel', program, address, key, context, tools, images),
    turnOffLocalModel: () => done('TurnOffLocalModel'),
    checks: async () => {
      const result = fields(await call('Checks'))
      return { ok: flag(result.ok), checks: list(result.checks, check) }
    },
    settings: async () => list(await call('Settings'), setting),
    setSetting: (key, value) => done('SetSetting', key, value),
    signIns: async () => list(await call('SignIns'), signIn),
    agents: async () => localAgents(await call('Agents')),
    connectAgent: (agent, server, mark) => done('ConnectAgent', agent, server, mark),
    removeAgent: (agent, server, mark) => done('RemoveAgent', agent, server, mark),
    cancelAgent: () => done('CancelAgent'),
    sudoRules: async () => sudoRules(await call('SudoRules')),
    acceptSudoRules: (list, agreed) => done('AcceptSudoRules', list, agreed),
    service: async () => service(await call('Service')),
    moveFromService: () => done('MoveFromService'),
    hasTray: async () => flag(await call('HasTray')),
    checkForUpdates: () => done('CheckForUpdates'),
    restartToUpdate: () => done('RestartToUpdate'),
    setAutoUpdates: (on) => done('SetAutoUpdates', on),
    openRelease: () => done('OpenRelease'),
    quit: () => done('Quit'),
  }
}

export const isServiceWord = (text: string) => /^service_[a-z_]+$/.test(text.trim())

export function watchingTheService(bridge: Bridge, refused: () => void): Bridge {
  const watched = Object.entries(bridge).map(([name, method]) => [
    name,
    async (...args: unknown[]) => {
      try {
        return await (method as (...args: unknown[]) => Promise<unknown>)(...args)
      } catch (error) {
        if (name !== 'service' && error instanceof Error && isServiceWord(error.message)) refused()
        throw error
      }
    },
  ])
  return Object.fromEntries(watched) as Bridge
}

const RUNTIME = '/wails/runtime.js'

interface Runtime {
  Call: { ByName: (name: string, ...args: unknown[]) => Promise<unknown> }
}

export async function appBridge(): Promise<Bridge> {
  const runtime = (await import(/* @vite-ignore */ RUNTIME)) as Runtime
  return bridgeOver((method, ...args) => runtime.Call.ByName(`main.Panel.${method}`, ...args))
}
