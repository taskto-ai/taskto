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
} from './scene'
import { RECONNECT_MAX_MS, RECONNECT_MS } from './usePresence'

export const SEND_EVERY_MS = 150
export const BUSY_WAIT_MS = 1000
export const ECHO_WAIT_MS = 10_000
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

type InFlight = { ops: WhiteboardOp[]; seq: number | null }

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
  private latest: WhiteboardSnapshot | null = null
  private since: WhiteboardOp[] = []
  private seq = 0
  private editor: Editor | null = null
  private marks: Marks = new Map()
  private inFlight: InFlight | null = null
  private halves: WhiteboardOp[][] = []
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
    this.pull(before)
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
    const ops = this.pending()
    if (ops.length && sizeOf(ops) < KEEPALIVE_BYTES) {
      whiteboardOps(this.options.opsUrl, ops, { keepalive: true }).catch(() => undefined)
    }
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

  private pending(): WhiteboardOp[] {
    if (!this.editor) return []
    const { elements, view, unfinished } = this.editor.read()
    return diff(this.server, elements, view, new Set([...unfinished, ...this.held()]), this.marks)
  }

  private next() {
    return batchOf(this.pending(), BATCH_OPS, BATCH_BYTES)
  }

  private pull(before: Board) {
    if (!this.editor) return
    const local = this.editor.read()
    const changes = rebase(before, this.server, new Map(local.elements.map((e) => [e.id, e])))
    const view = rebaseView(before.view, this.server.view, local.view)
    if (changes.length || view) this.editor.write(changes, view)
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
    const ops = this.halves.shift() ?? this.next()
    const written = JSON.stringify(ops)
    if (!ops.length || written === this.settledOps) {
      this.rest()
      return
    }
    const flight: InFlight = { ops, seq: null }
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
    this.echo = setTimeout(() => this.read(), ECHO_WAIT_MS)
  }

  private settle() {
    clearTimeout(this.echo)
    this.inFlight = null
    this.schedule()
  }

  private failed(flight: InFlight, e: unknown) {
    if (this.stopped || this.inFlight !== flight) return
    const status = e instanceof ApiError ? e.status : 0
    if (status === 429) {
      this.inFlight = null
      if (this.halves.length) this.halves.unshift(flight.ops)
      this.notBefore = Date.now() + BUSY_WAIT_MS
      this.schedule()
    } else if (otherFormat(e)) {
      this.close('outdated')
    } else if (status === 403 && e instanceof ApiError) {
      this.inFlight = null
      this.set({ readOnly: true, refused: e })
      this.rest()
    } else if (e instanceof ApiError && e.code === 'whiteboard_image_missing') {
      if (!this.sendAgain(flight)) this.refuse(flight, e)
    } else if ((status === 400 || status === 413) && e instanceof ApiError) {
      this.refuse(flight, e)
    } else {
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
    this.inFlight = null
    this.images.add(image, bytes, '')
    this.changed()
    return true
  }

  private refuse(flight: InFlight, e: ApiError) {
    this.inFlight = null
    if (flight.ops.length > 1) {
      const middle = Math.ceil(flight.ops.length / 2)
      this.halves.unshift(flight.ops.slice(0, middle), flight.ops.slice(middle))
    } else {
      this.editor?.write(
        revert(flight.ops, this.server),
        flight.ops.some((op) => op.op === 'view') ? this.server.view : null,
      )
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
    clearTimeout(this.echo)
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

  private landed(snapshot: WhiteboardSnapshot): boolean {
    const flight = this.inFlight
    if (!flight) return false
    if (flight.seq !== null) return snapshot.seq >= flight.seq
    const ids = new Set(snapshot.elements.map((e) => (e as LocalElement).id))
    return flight.ops.some((op) => op.op === 'add' && ids.has(String(op.element.id)))
  }

  private land(snapshot: WhiteboardSnapshot) {
    this.reading = 0
    const later = this.buffered.filter((b) => b.seq > snapshot.seq)
    const ops = later.flatMap((b) => b.ops)
    this.buffered = []
    this.seq = Math.max(snapshot.seq, ...later.map((b) => b.seq))
    this.latest = snapshot
    this.images.note(imagesOf(snapshot.elements as LocalElement[]))
    this.images.note(imagesOf(ops.flatMap((op) => (op.op === 'add' ? [op.element] : []))))
    const first = this.state.opening === null
    if (this.editor) {
      const flight = this.inFlight
      const before = flight && this.landed(snapshot) ? applyOps(this.server, flight.ops) : this.server
      this.server = applyOps(boardOf(this.editor.restore(snapshot.elements), snapshot.appState), ops)
      this.inFlight = null
      this.settledOps = ''
      this.halves = []
      this.pull(before)
    } else {
      this.since = ops
    }
    const note = !first && snapshot.discarded > 0 ? { seq: snapshot.seq, discarded: snapshot.discarded } : null
    this.set({ status: 'live', opening: this.state.opening ?? snapshot, replaced: this.state.replaced ?? note })
    this.schedule()
  }

  private receive(batch: { seq: number; ops: WhiteboardOp[] }) {
    if (this.reading) {
      this.buffered.push(batch)
      return
    }
    if (batch.seq <= this.seq) return
    this.seq = batch.seq
    this.images.note(imagesOf(batch.ops.flatMap((op) => (op.op === 'add' ? [op.element] : []))))
    if (!this.editor) {
      this.since.push(...batch.ops)
      return
    }
    const before = this.server
    this.server = applyOps(before, batch.ops)
    this.pull(before)
    if (this.inFlight?.seq != null && this.seq >= this.inFlight.seq) this.settle()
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
