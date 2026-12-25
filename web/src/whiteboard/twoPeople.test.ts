// @vitest-environment jsdom

import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { WhiteboardOp } from '../api'
import { beginSession, resetSession } from '../session'
import { fakeStreams } from '../test/fakes'
import { applyOps, type Board, boardOf, type LocalElement, type Props } from './scene'
import { type BoardState, BoardSync, type Editor } from './sync'

type Shape = LocalElement & Props
type Event = { type: string; data?: unknown }
type Fault = 'none' | '429' | '403' | '400' | '503' | 'lost' | 'resync' | 'silent'
type Person = {
  name: string
  scene: Map<string, Shape>
  sync: BoardSync
  streams: ReturnType<typeof fakeStreams>
  source: unknown
  events: Event[]
  state: BoardState | null
  meant: Map<string, unknown>
  known: Map<string, unknown>
  unsure: Map<string, unknown>
  sent: Map<string, unknown>
  own: Map<string, unknown>
  last: Map<string, unknown>
  gone: Set<string>
  undo: Array<() => void>
  before: Promise<unknown>
}

const SEEDS = 40
const STEPS = 50
const KEYS = ['x', 'y', 'strokeColor']
const OWNED: Record<string, readonly string[]> = { ann: ['x'], ben: ['y', 'strokeColor'] }
const FAULTS: readonly Fault[] = ['none', '429', '403', '400', '503', 'lost', 'resync', 'silent']
const REFUSALS = {
  '429': [429, 'whiteboard_rate_limited'],
  '403': [403, 'space_read_only'],
  '400': [400, 'whiteboard_invalid'],
  '503': [503, 'internal'],
} as const

const shape = (id: string, more: Props = {}) =>
  ({
    id,
    type: 'rectangle',
    x: 0,
    y: 0,
    width: 5,
    height: 5,
    strokeColor: '#000000',
    index: `a${id}`,
    boundElements: [],
    version: 1,
    versionNonce: 1,
    updated: 1,
    ...more,
  }) as unknown as Shape

function numbers(seed: number) {
  let state = (seed * 7919 + 1) >>> 0
  const next = () => {
    state = (state * 1664525 + 1013904223) >>> 0
    return state / 2 ** 32
  }
  for (let i = 0; i < 5; i++) next()
  return { next, below: (most: number) => Math.floor(next() * most) }
}

const shown = (elements: Iterable<Props>) =>
  [...elements]
    .filter((e) => !e.isDeleted)
    .map((e) => JSON.stringify([e.id, ...KEYS.map((key) => e[key])]))
    .sort()

beforeEach(() => {
  vi.useFakeTimers()
  beginSession(1)
})
afterEach(() => {
  vi.useRealTimers()
  resetSession()
  vi.unstubAllGlobals()
})

async function run(seed: number, fault: Fault, owned = false, leaves = false): Promise<string[]> {
  const random = numbers(seed)
  const people: Person[] = []
  const problems: string[] = []
  const writer = new Map<string, string>()
  const stored = new Set<string>()
  let board: Board = boardOf([shape('1'), shape('2'), shape('3')], {})
  let seq = 5
  let nonce = 10
  let quiet = false
  const cut = new Set<string>()

  const pause = (most: number) => new Promise((done) => setTimeout(done, random.below(most)))
  const json = (status: number, body: unknown) =>
    new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

  const restored = (person: Person, id: string) => {
    for (const key of KEYS) {
      person.known.delete(`${id} ${key}`)
      person.own.delete(`${id} ${key}`)
      person.meant.set(`${id} ${key}`, person.scene.get(id)?.[key])
    }
  }

  const accept = (person: Person, ops: WhiteboardOp[], meantThen: Map<string, unknown>, lost: boolean) => {
    for (const op of ops) {
      if (op.op === 'delete') {
        for (const each of people) each.gone.add(op.id)
        if (!person.scene.get(op.id)?.isDeleted) restored(person, op.id)
      }
      if (op.op !== 'update' && op.op !== 'add') continue
      const id = op.op === 'add' ? String(op.element.id) : op.id
      if (op.op === 'add') person.gone.delete(id)
      const have = board.elements.get(id)
      const here = person.scene.get(id)
      for (const key of KEYS) {
        const value = op.op === 'add' ? op.element[key] : op.set?.[key]
        const at = `${id} ${key}`
        if (Boolean(have) === (op.op === 'add') || value === undefined) continue
        person.known.set(at, value)
        stored.add(`${at} ${value}`)
        if (lost) person.unsure.set(at, value)
        if (value === have?.[key]) continue
        const meant = meantThen.has(at) && meantThen.get(at) === value
        const again = person.unsure.has(at) && person.unsure.get(at) === value
        if (have && !meant && !again && writer.get(at) !== person.name) {
          problems.push(`${person.name} wrote ${at} = ${value} over ${have[key]} without having changed it`)
        }
        writer.set(at, person.name)
        if (here && here[key] !== value && person.own.get(at) === here[key]) person.meant.set(at, here[key])
      }
    }
    board = applyOps(board, ops)
    seq++
    for (const other of people) other.events.push({ type: 'ops', data: { seq, ops: structuredClone(ops) } })
    return seq
  }

  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    const person = people.find((p) => String(input).split('/')[2] === p.name) as Person
    if (init?.method !== 'POST') {
      await pause(80)
      const elements = structuredClone([...board.elements.values()])
      const read = { version: 2, elements, appState: {}, seq, discarded: 0 }
      await pause(80)
      return json(200, read)
    }
    const { ops } = JSON.parse(String(init.body)) as { ops: WhiteboardOp[] }
    const meantThen = new Map(person.meant)
    person.sent = new Map()
    for (const op of ops) {
      if (op.op !== 'update' && op.op !== 'add') continue
      const [id, set] = op.op === 'add' ? [op.element.id, op.element] : [op.id, op.set]
      for (const key of KEYS) if (set?.[key] !== undefined) person.sent.set(`${id} ${key}`, set[key])
    }
    const { before } = person
    const arrived = Promise.all([before, pause(200)])
    person.before = arrived
    await arrived
    if (cut.has(person.name) && !init.keepalive) return new Promise<Response>(() => undefined)
    const fails = !quiet && random.next() < 0.25
    if (fails && fault in REFUSALS) {
      const [status, code] = REFUSALS[fault as keyof typeof REFUSALS]
      return json(status, { error: 'no', code })
    }
    if (fails && fault === 'silent' && random.next() < 0.5) return new Promise<Response>(() => undefined)
    const taken = accept(person, ops, meantThen, fails && (fault === 'lost' || fault === 'silent'))
    await pause(200)
    if (fails && fault === 'lost') throw new TypeError('Failed to fetch')
    if (fails && fault === 'silent') return new Promise<Response>(() => undefined)
    return json(200, { seq: taken })
  })

  const join = async (name: string) => {
    const streams = fakeStreams()
    const scene = new Map<string, Shape>()
    const person = {
      name,
      scene,
      streams,
      events: [],
      state: null,
      meant: new Map(),
      known: new Map(),
      unsure: new Map(),
      sent: new Map(),
      own: new Map(),
      last: new Map(),
      gone: new Set(),
      undo: [],
      before: Promise.resolve(),
    } as unknown as Person
    people.push(person)
    person.sync = new BoardSync({
      snapshotUrl: `/api/${name}`,
      opsUrl: `/api/${name}/ops`,
      liveUrl: `/api/${name}/live`,
      canWrite: true,
      factory: streams.factory,
      onState: (state) => {
        person.state = state
      },
    })
    person.source = streams.sources.at(-1)
    streams.sources.at(-1)?.send({ type: 'ready' })
    await vi.advanceTimersByTimeAsync(300)
    const elements = (person.state?.opening?.elements ?? []) as Shape[]
    for (const element of elements) {
      scene.set(element.id, { ...element })
      for (const key of KEYS) person.known.set(`${element.id} ${key}`, element[key])
    }
    const editor: Editor = {
      restore: (all) => all as LocalElement[],
      read: () => ({ elements: [...scene.values()], view: {}, unfinished: new Set() }),
      write: (changes) => {
        for (const change of changes) {
          const have = scene.get(change.id)
          const set =
            'set' in change
              ? change.set
              : 'remove' in change
                ? { isDeleted: true }
                : { ...change.add, isDeleted: false }
          if ('add' in change) person.gone.delete(change.id)
          for (const [key, value] of Object.entries(set)) {
            const at = `${change.id} ${key}`
            const mine = person.own.get(at)
            const unsent =
              person.own.has(at) && person.meant.has(at) && !stored.has(`${at} ${mine}`) && !person.sent.has(at)
            if ('set' in change && KEYS.includes(key) && unsent && mine !== value && fault !== '400') {
              problems.push(`${person.name} lost ${at} = ${mine} to ${value} before it was sent`)
            }
            person.known.set(`${change.id} ${key}`, value)
            person.meant.delete(`${change.id} ${key}`)
            if (person.sent.get(`${change.id} ${key}`) === value) person.unsure.set(`${change.id} ${key}`, value)
            else person.unsure.delete(`${change.id} ${key}`)
            person.own.delete(`${change.id} ${key}`)
          }
          scene.set(change.id, { ...have, ...set, version: Number(have?.version ?? 0) + 1 } as Shape)
        }
      },
    }
    person.sync.attach(editor, elements)
  }

  const hear = (person: Person, all: boolean) => {
    const source = person.streams.sources.at(-1)
    if (person.source !== source) {
      person.source = source
      person.events = []
      source?.send({ type: 'ready' })
      return
    }
    const count = all ? person.events.length : random.below(person.events.length + 1)
    for (const event of person.events.splice(0, count)) source?.send(event)
  }

  const change = (person: Person, id: string, key: string, value: unknown) => {
    const have = person.scene.get(id) as Shape
    const at = `${id} ${key}`
    person.own.set(at, value)
    person.last.set(at, value)
    if (person.known.get(at) === value) person.meant.delete(at)
    else person.meant.set(at, value)
    person.scene.set(id, { ...have, [key]: value, version: Number(have.version) + 1, versionNonce: ++nonce })
    if (key === 'isDeleted' && !value && person.gone.has(id)) restored(person, id)
    person.sync.changed()
  }

  const edit = (person: Person, id: string, key: string, value: unknown) => {
    const old = (person.scene.get(id) as Shape)[key]
    change(person, id, key, value)
    person.undo.push(() => change(person, id, key, old))
  }

  const act = (person: Person, step: number) => {
    const live = [...person.scene.values()].filter((e) => !e.isDeleted)
    const { id } = live[random.below(live.length)] ?? { id: '' }
    const what = random.next()
    if (what < 0.35 && id) {
      const keys = owned ? OWNED[person.name] : KEYS
      const key = keys[random.below(keys.length)]
      edit(person, id, key, key === 'strokeColor' ? `#${String(step + 1).padStart(6, '0')}` : step + 1)
    } else if (what < 0.45 && id && !owned) {
      edit(person, id, 'isDeleted', true)
    } else if (what < 0.55 && !owned) {
      const added = `${person.name}${step}`
      person.scene.set(added, shape(added, { isDeleted: true }))
      edit(person, added, 'isDeleted', false)
    } else if (what < 0.8) {
      person.undo.pop()?.()
    } else if (what < 0.84) {
      person.events.push({ type: 'reload', data: { seq } })
    } else if (what < 0.9 && fault === 'resync') {
      person.events = []
      person.streams.sources.at(-1)?.send({ type: 'resync' })
    }
  }

  for (const name of ['ann', 'ben']) await join(name)
  for (let step = 0; step < STEPS; step++) {
    act(people[random.below(2)], step)
    for (const person of people) hear(person, false)
    await vi.advanceTimersByTimeAsync(random.below(150))
  }
  quiet = true
  if (leaves) {
    if (random.next() < 0.5) cut.add('ann')
    people[0].sync.leave()
    people[0].sync.end()
  }
  if (fault === 'silent') for (const person of people) person.events.push({ type: 'reload', data: { seq } })
  for (let i = 0; i < 160; i++) {
    for (const person of people) hear(person, true)
    await vi.advanceTimersByTimeAsync(250)
  }
  const wanted = shown(board.elements.values())
  if (owned) {
    for (const person of people) {
      for (const [at, value] of person.last) {
        const [id, key] = at.split(' ')
        const now = board.elements.get(id)?.[key]
        if (now !== value) problems.push(`${person.name} left ${at} at ${value} and the server has ${now}`)
      }
    }
  }
  for (const person of leaves ? people.slice(1) : people) {
    const writes = !person.state?.readOnly
    if (writes && person.sync.unsaved()) problems.push(`${person.name} still has something unsaved`)
    if (writes && JSON.stringify(shown(person.scene.values())) !== JSON.stringify(wanted)) {
      problems.push(`${person.name} sees ${shown(person.scene.values())} and the server has ${wanted}`)
    }
    person.sync.end()
  }
  return problems.map((problem) => `seed ${seed}: ${problem}`)
}

test.each(FAULTS)(
  'two people change, undo and redo at random, and nobody’s change is lost to one not made (%s)',
  async (fault) => {
    const problems: string[] = []
    for (let seed = 0; seed < SEEDS; seed++) problems.push(...(await run(seed, fault)))
    expect(problems).toEqual([])
  },
  60_000,
)

test.each<Fault>(['none', '429', '503', 'lost', 'resync', 'silent'])(
  'two people change different things, and what each did last is what is stored (%s)',
  async (fault) => {
    const problems: string[] = []
    for (let seed = 0; seed < SEEDS; seed++) problems.push(...(await run(seed, fault, true)))
    expect(problems).toEqual([])
  },
  60_000,
)

test('a person who leaves the page with a save on its way leaves what they did last', async () => {
  const problems: string[] = []
  for (let seed = 0; seed < SEEDS * 4; seed++) problems.push(...(await run(seed, 'none', true, true)))
  expect(problems).toEqual([])
}, 60_000)
