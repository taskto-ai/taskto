import {
  ApiError,
  WHITEBOARD_FORMAT,
  type WhiteboardOp,
  type WhiteboardOpsReply,
  type WhiteboardSnapshot,
  whiteboardOps,
  whiteboardSnapshot,
} from '../api'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { onSessionChange, sameSession, sessionUser } from '../session'
import { type Adding, embeddedPicture, type FailedImage, ImageUploads } from './images'
import {
  applyOps,
  type Board,
  batchOf,
  boardOf,
  type Change,
  catchUp,
  diff,
  EMPTY_BOARD,
  imageOf,
  imagesOf,
  type LocalElement,
  type Marks,
  type Props,
  parseOps,
  parseReplaced,
  type Replaced,
  rebase,
  rebaseView,
  revert,
  sameBatch,
  seenIn,
  targetOf,
} from './scene'
import { RECONNECT_MAX_MS, RECONNECT_MS } from './usePresence'

export const SEND_EVERY_MS = 150
export const BUSY_WAIT_MS = 1000
export const ECHO_WAIT_MS = 10_000
const MAX_OPS = 500
const BATCH_OPS = 400
const BATCH_BYTES = 200 << 10
const CHARGED_BYTES = 16 << 10
const KEEPALIVE_BYTES = 60_000
export const DRAIN_MS = 10 * 60_000

export type BoardStatus = 'connecting' | 'live' | 'retrying' | 'gone' | 'invalid' | 'large' | 'outdated' | 'saving'
export type Closed = 'gone' | 'invalid' | 'large' | 'outdated'
export type BoardState = {
  status: BoardStatus
  opening: WhiteboardSnapshot | null
  replaced: Replaced | null
  refused: ApiError | null
  adding: Adding | null
  failed: readonly FailedImage[]
  readOnly: boolean
}

export type Editor = {
  restore: (elements: readonly unknown[]) => readonly LocalElement[]
  read: () => { elements: readonly LocalElement[]; view: Props; unfinished: ReadonlySet<string> }
  write: (changes: readonly Change[], view: Props | null) => void
  files?: () => Readonly<Record<string, { dataURL: string }>>
}

export type SyncOptions = {
  snapshotUrl: string
  opsUrl: string
  liveUrl: string
  canWrite: boolean
  factory: EventSourceFactory
  onState: (state: BoardState) => void
}

export type Left = 'saved' | 'lost' | 'ended'
export type Drained = (left: Left, reason: unknown) => void

type InFlight = {
  ops: WhiteboardOp[]
  seq: number | null
  heard: number | null
  counted: boolean
  over: boolean
  until: number | null
}

export const EMPTY_STATE: BoardState = {
  status: 'connecting',
  opening: null,
  replaced: null,
  refused: null,
  adding: null,
  failed: [],
  readOnly: false,
}

const sizeOf = (ops: readonly WhiteboardOp[]) => new TextEncoder().encode(JSON.stringify(ops)).length
const OUTDATED = new Set(['whiteboard_outdated', 'invalid_json'])
const otherFormat = (e: unknown) => e instanceof ApiError && e.status === 400 && OUTDATED.has(e.code ?? '')
const CLOSED: Record<number, Closed> = { 400: 'invalid', 404: 'gone', 413: 'large' }
const closedBy = (e: unknown): Closed | undefined =>
  otherFormat(e) ? 'outdated' : e instanceof ApiError ? CLOSED[e.status] : undefined
const speaksOurFormat = (snapshot: WhiteboardSnapshot) =>
  snapshot.version === WHITEBOARD_FORMAT && Array.isArray(snapshot.elements)

function frozen(editor: Editor): Editor {
  const last = editor.read()
  const scene = new Map(last.elements.map((e) => [e.id, { ...e } as LocalElement & Props]))
  let view = last.view
  const files = editor.files?.() ?? {}
  return {
    files: () => files,
    restore: editor.restore,
    read: () => ({ elements: [...scene.values()], view, unfinished: new Set() }),
    write: (changes, shown) => {
      for (const change of changes) {
        const have = scene.get(change.id)
        if ('remove' in change && !have) continue
        const set = 'remove' in change ? { isDeleted: true } : 'set' in change ? change.set : change.add
        const back = 'add' in change ? { isDeleted: false } : {}
        const version = Math.max(Number(have?.version ?? 0), Number((set as Props).version ?? 0)) + 1
        scene.set(change.id, { ...have, ...set, ...back, version } as LocalElement & Props)
      }
      view = { ...view, ...shown }
    },
  }
}

export class BoardSync {
  private state = EMPTY_STATE
  private server: Board = EMPTY_BOARD
  private base: Board = EMPTY_BOARD
  private latest: WhiteboardSnapshot | null = null
  private since: WhiteboardOp[] = []
  private seq = 0
  private editor: Editor | null = null
  private marks: Marks = new Map()
  private inFlight: InFlight | null = null
  private halves: Array<ReadonlySet<string>> = []
  private settledOps = ''
  private source: ReturnType<EventSourceFactory> | null = null
  private retry: ReturnType<typeof setTimeout> | undefined
  private timer: ReturnType<typeof setTimeout> | undefined
  private echo: ReturnType<typeof setTimeout> | undefined
  private notBefore = 0
  private refusals = 0
  private reading = 0
  private reads = 0
  private buffered: Array<{ seq: number; ops: WhiteboardOp[] }> = []
  private stopped = false
  private drained: Drained | null = null
  private life: ReturnType<typeof setTimeout> | undefined
  private readonly sentAgain = new Set<string>()
  readonly images: ImageUploads
  onCleaned: ((id: string) => void) | null = null
  private readonly me = sessionUser()
  private readonly same = sameSession()
  private readonly unwatch: () => void

  constructor(private readonly options: SyncOptions) {
    this.unwatch = onSessionChange(() => {
      if (!this.same()) this.over('ended')
    })
    this.images = new ImageUploads(this.imagesUrl, {
      progress: (adding) => {
        if (adding || this.state.adding) this.set({ adding })
      },
      saved: (id, cleaned) => {
        this.changed()
        if (cleaned) this.onCleaned?.(id)
      },
      failed: (id, failure) => this.notAdded(id, failure),
    })
    window.addEventListener('online', this.online)
    this.connect()
  }

  get imagesUrl() {
    return `${this.options.snapshotUrl}/images`
  }

  imageFailed(failure: FailedImage) {
    this.set({ failed: [...this.state.failed, failure] })
  }

  attach(editor: Editor, opened: readonly LocalElement[]) {
    if (this.stopped || !this.latest || !this.state.opening) return
    this.editor = editor
    const stored = boardOf(this.state.opening.elements, this.state.opening.appState)
    const before: Board = {
      elements: new Map([...stored.elements, ...boardOf(opened, {}).elements]),
      view: stored.view,
    }
    const now =
      this.latest === this.state.opening ? before : boardOf(editor.restore(this.latest.elements), this.latest.appState)
    this.server = applyOps(now, this.since)
    this.since = []
    this.base = before
    this.pull()
    this.schedule()
  }

  detach() {
    this.editor = this.editor && !this.stopped ? frozen(this.editor) : null
  }

  finish(drained: Drained): boolean {
    if (this.stopped || !this.unsaved()) {
      this.end()
      return false
    }
    this.drained = drained
    this.life = setTimeout(() => this.over('lost'), DRAIN_MS)
    this.set({ refused: null, failed: [] })
    this.schedule(0)
    return true
  }

  changed() {
    this.settledOps = ''
    this.schedule()
  }

  flush() {
    clearTimeout(this.timer)
    this.timer = undefined
    this.send()
  }

  leave() {
    if (!this.canSend()) return
    const ops = this.last()
    if (ops) whiteboardOps(this.options.opsUrl, ops, { keepalive: true }).catch(() => undefined)
  }

  unsaved(): boolean {
    if (!this.editor || !this.mayWrite()) return false
    if (this.inFlight || this.halves.length || this.held().size) return true
    const ops = this.next()
    return ops.length > 0 && JSON.stringify(ops) !== this.settledOps
  }

  clearNotices() {
    this.set({ replaced: null, refused: null, failed: [] })
  }

  end() {
    this.stopped = true
    this.reads++
    this.reading = 0
    clearTimeout(this.retry)
    clearTimeout(this.timer)
    clearTimeout(this.echo)
    clearTimeout(this.life)
    this.source?.close()
    this.source = null
    this.images.end()
    this.unwatch()
    window.removeEventListener('online', this.online)
  }

  private over(left: Left) {
    const { drained } = this
    this.drained = null
    this.end()
    drained?.(left, this.state.refused ?? this.state.failed[0]?.error)
  }

  private rest() {
    if (this.drained && !this.unsaved()) this.over(this.state.refused || this.state.failed.length ? 'lost' : 'saved')
  }

  private close(status: Closed) {
    this.over('lost')
    this.set({ status, adding: null })
  }

  private readonly online = () => {
    if (this.stopped || this.state.status !== 'retrying') return
    this.refusals = 0
    clearTimeout(this.retry)
    this.connect()
  }

  private set(patch: Partial<BoardState>) {
    this.state = { ...this.state, ...patch }
    this.options.onState(this.state)
  }

  private mayWrite() {
    return this.options.canWrite && !this.state.readOnly
  }

  private canSend() {
    return !this.stopped && this.editor !== null && this.mayWrite() && this.state.status === 'live'
  }

  private held(): Set<string> {
    const elements = this.editor?.read().elements ?? []
    const waiting = elements.filter((element) => {
      const image = element.isDeleted ? null : imageOf(element)
      return image !== null && this.images.holds(image)
    })
    return new Set(waiting.map(({ id }) => id))
  }

  private notAdded(image: string, failure: FailedImage) {
    const shown = this.editor?.read().elements.filter((element) => !element.isDeleted && imageOf(element) === image)
    this.imageFailed(failure)
    if (shown?.length) {
      this.editor?.write(
        shown.map(({ id }) => ({ id, remove: true })),
        null,
      )
    }
    this.schedule()
  }

  private pending(server = this.server): WhiteboardOp[] {
    if (!this.editor) return []
    const { elements, view, unfinished } = this.editor.read()
    return diff(
      server,
      elements,
      view,
      new Set([...unfinished, ...this.held()]),
      server === this.server ? this.marks : undefined,
    )
  }

  private last(): WhiteboardOp[] | undefined {
    const sending = this.sending()
    const flight = this.inFlight
    this.base = applyOps(this.base, seenIn(sending, this.server))
    this.inFlight = null
    this.pull()
    this.inFlight = flight
    const unlanded = this.pending()
    const landed = sending.length ? this.pending(applyOps(this.server, sending)) : []
    const said = new Set(unlanded.map((op) => JSON.stringify(op)))
    const both = [...unlanded, ...landed.filter((op) => !said.has(JSON.stringify(op)))]
    const fits = (ops: WhiteboardOp[]) => ops.length > 0 && ops.length <= MAX_OPS && sizeOf(ops) < KEEPALIVE_BYTES
    return [both, unlanded, landed].find(fits)
  }

  private next() {
    return batchOf(this.pending(), BATCH_OPS, BATCH_BYTES)
  }

  private half(): WhiteboardOp[] {
    while (this.halves.length) {
      const targets = this.halves.shift()
      const ops = this.pending().filter((op) => targets?.has(targetOf(op)))
      if (ops.length) return batchOf(ops, BATCH_OPS, BATCH_BYTES)
    }
    return []
  }

  private sending(): readonly WhiteboardOp[] {
    const flight = this.inFlight
    if (!flight || flight.counted) return []
    if (!this.landed(flight)) return flight.ops
    flight.counted = true
    this.base = applyOps(this.base, flight.ops)
    return []
  }

  private pull() {
    if (!this.editor) return
    const sending = this.sending()
    const { elements, view } = this.editor.read()
    const local = new Map(elements.map((e) => [e.id, e]))
    const before = applyOps(this.base, sending)
    const after = applyOps(this.server, sending)
    const changes = rebase(before, after, local)
    const shown = rebaseView(before.view, after.view, view)
    this.base = catchUp(this.base, this.server, sending, local, view)
    if (changes.length || shown) this.editor.write(changes, shown)
  }

  private takeBack() {
    clearTimeout(this.echo)
    this.inFlight = null
    this.pull()
  }

  private schedule(wait = SEND_EVERY_MS) {
    this.rest()
    if (!this.canSend() || this.inFlight || this.timer !== undefined) return
    this.timer = setTimeout(
      () => {
        this.timer = undefined
        this.send()
      },
      Math.max(wait, this.notBefore - Date.now()),
    )
  }

  private send() {
    if (!this.canSend() || this.inFlight) return
    this.pull()
    const half = this.half()
    const ops = half.length ? half : this.next()
    const written = JSON.stringify(ops)
    if (!ops.length || written === this.settledOps) {
      this.rest()
      return
    }
    const flight: InFlight = { ops, seq: null, heard: null, counted: false, over: false, until: null }
    this.inFlight = flight
    this.notBefore = Date.now() + Math.max(SEND_EVERY_MS, (written.length / CHARGED_BYTES) * 100)
    whiteboardOps(this.options.opsUrl, ops).then(
      (reply) => this.accepted(flight, reply, written),
      (e: unknown) => this.failed(flight, e),
    )
  }

  private accepted(flight: InFlight, reply: WhiteboardOpsReply, written: string) {
    if (this.stopped || this.inFlight !== flight) return
    flight.seq = reply.seq
    this.settledOps = written
    if (this.seq >= reply.seq) {
      this.settle()
      return
    }
    this.waitFor(flight)
  }

  private waitFor(flight: InFlight) {
    clearTimeout(this.echo)
    flight.until ??= Date.now() + ECHO_WAIT_MS
    this.echo = setTimeout(() => {
      flight.over = true
      if (this.state.status === 'live' && !this.reading) this.read()
    }, flight.until - Date.now())
  }

  private settle() {
    clearTimeout(this.echo)
    this.pull()
    this.inFlight = null
    this.schedule()
  }

  private failed(flight: InFlight, e: unknown) {
    if (this.stopped || this.inFlight !== flight) return
    const status = e instanceof ApiError ? e.status : 0
    if (status === 429) {
      this.takeBack()
      if (this.halves.length) this.halves.unshift(new Set(flight.ops.map(targetOf)))
      this.notBefore = Date.now() + BUSY_WAIT_MS
      this.schedule()
    } else if (otherFormat(e)) {
      this.close('outdated')
    } else if (status === 403 && e instanceof ApiError) {
      this.takeBack()
      this.set({ readOnly: true, refused: e })
      this.rest()
    } else if (e instanceof ApiError && e.code === 'whiteboard_image_missing') {
      if (!this.sendAgain(flight)) this.refuse(flight, e)
    } else if ((status === 400 || status === 413) && e instanceof ApiError) {
      this.refuse(flight, e)
    } else {
      flight.over = true
      this.reconnect()
    }
  }

  private sendAgain(flight: InFlight): boolean {
    const [op] = flight.ops
    const image = flight.ops.length === 1 && op.op === 'add' ? imageOf(op.element) : null
    if (image === null || this.sentAgain.has(image)) return false
    const bytes = embeddedPicture(this.editor?.files?.()[image]?.dataURL)
    if (!bytes) return false
    this.sentAgain.add(image)
    this.takeBack()
    this.images.add(image, bytes, '')
    this.changed()
    return true
  }

  private refuse(flight: InFlight, e: ApiError) {
    this.takeBack()
    if (flight.ops.length > 1) {
      const middle = Math.ceil(flight.ops.length / 2)
      const targets = flight.ops.map(targetOf)
      this.halves.unshift(new Set(targets.slice(0, middle)), new Set(targets.slice(middle)))
    } else {
      this.editor?.write(
        revert(flight.ops, this.server),
        flight.ops.some((op) => op.op === 'view') ? this.server.view : null,
      )
      this.pull()
      this.set({ refused: e })
    }
    this.schedule()
  }

  private reconnect() {
    if (this.stopped) return
    this.source?.close()
    this.source = null
    this.reads++
    this.reading = 0
    this.buffered = []
    clearTimeout(this.retry)
    clearTimeout(this.timer)
    this.timer = undefined
    this.set({ status: 'retrying' })
    this.retry = setTimeout(() => this.connect(), Math.min(RECONNECT_MS * 2 ** this.refusals, RECONNECT_MAX_MS))
    this.refusals++
  }

  private read() {
    if (this.stopped) return
    const id = ++this.reads
    this.reading = id
    whiteboardSnapshot(this.options.snapshotUrl).then(
      (snapshot) => {
        if (this.stopped || this.reading !== id) return
        if (speaksOurFormat(snapshot)) this.land(snapshot)
        else this.close('outdated')
      },
      (e: unknown) => {
        if (this.stopped || this.reading !== id) return
        this.unread(e)
      },
    )
  }

  private unread(e: unknown) {
    this.reading = 0
    const closed = closedBy(e)
    if (closed) this.close(closed)
    else this.reconnect()
  }

  private whyRefused() {
    this.source?.close()
    this.source = null
    const id = ++this.reads
    this.reading = id
    whiteboardSnapshot(this.options.snapshotUrl).then(
      (snapshot) => {
        if (this.stopped || this.reading !== id) return
        if (speaksOurFormat(snapshot)) this.reconnect()
        else this.close('outdated')
      },
      (e: unknown) => {
        if (!this.stopped && this.reading === id) this.unread(e)
      },
    )
  }

  private landed(flight: InFlight): boolean {
    const seq = flight.seq ?? flight.heard
    if (seq !== null) return this.seq >= seq
    return flight.ops.some((op) => {
      const have = op.op === 'add' && this.server.elements.get(String(op.element.id))
      return have && have.versionNonce === op.element.versionNonce
    })
  }

  private relay(server: Board, seq: number) {
    const flight = this.inFlight
    this.server = server
    this.seq = seq
    if (!flight) {
      this.pull()
      return
    }
    const landed = this.landed(flight)
    if (!flight.over && !(landed && flight.seq !== null)) {
      this.pull()
      this.waitFor(flight)
      return
    }
    clearTimeout(this.echo)
    if (landed) this.pull()
    else this.base = applyOps(this.base, seenIn(flight.ops, server))
    this.inFlight = null
    this.pull()
  }

  private land(snapshot: WhiteboardSnapshot) {
    this.reading = 0
    const later = this.buffered.filter((b) => b.seq > snapshot.seq)
    const ops = later.flatMap((b) => b.ops)
    this.buffered = []
    const seq = Math.max(snapshot.seq, ...later.map((b) => b.seq))
    this.latest = snapshot
    this.images.note(imagesOf(snapshot.elements as LocalElement[]))
    this.images.note(imagesOf(ops.flatMap((op) => (op.op === 'add' ? [op.element] : []))))
    const first = this.state.opening === null
    if (this.editor) {
      this.settledOps = ''
      this.halves = []
      this.relay(applyOps(boardOf(this.editor.restore(snapshot.elements), snapshot.appState), ops), seq)
    } else {
      this.seq = seq
      this.since = ops
    }
    const note = !first && snapshot.discarded > 0 ? { seq: snapshot.seq, discarded: snapshot.discarded } : null
    this.set({ status: 'live', opening: this.state.opening ?? snapshot, replaced: this.state.replaced ?? note })
    this.schedule()
  }

  private receive(batch: { seq: number; ops: WhiteboardOp[] }) {
    const flight = this.inFlight
    if (flight && batch.seq > this.seq && sameBatch(flight.ops, batch.ops)) flight.heard ??= batch.seq
    if (this.reading) {
      this.buffered.push(batch)
      return
    }
    if (batch.seq <= this.seq) return
    this.images.note(imagesOf(batch.ops.flatMap((op) => (op.op === 'add' ? [op.element] : []))))
    if (!this.editor) {
      this.seq = batch.seq
      this.since.push(...batch.ops)
      return
    }
    this.seq = batch.seq
    this.server = applyOps(this.server, batch.ops)
    this.pull()
    if (flight && flight.seq !== null && this.seq >= flight.seq) this.settle()
  }

  private connect() {
    if (this.stopped || this.me === null) return
    this.source?.close()
    const source = this.options.factory(this.options.liveUrl)
    let answered = false
    this.source = source
    source.onmessage = (message) => {
      if (source !== this.source) return
      let event: { type?: unknown; data?: unknown }
      try {
        event = JSON.parse(message.data)
      } catch {
        return
      }
      this.refusals = 0
      answered = true
      this.heard(event)
    }
    source.onerror = () => {
      if (source !== this.source || source.readyState !== 2) return
      if (answered) this.reconnect()
      else this.whyRefused()
    }
  }

  private heard(event: { type?: unknown; data?: unknown }) {
    switch (event.type) {
      case 'ready':
      case 'reload':
        this.read()
        break
      case 'ops': {
        const batch = parseOps(event.data)
        if (batch) this.receive(batch)
        else this.reconnect()
        break
      }
      case 'replaced': {
        const note = parseReplaced(event.data)
        if (!note) {
          this.reconnect()
          break
        }
        this.set({ replaced: note })
        this.buffered = []
        this.read()
        break
      }
      case 'resync':
        this.reconnect()
        break
    }
  }
}
