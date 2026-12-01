import type { WhiteboardOp, WhiteboardShape } from '../api'

export type LiveEvent = { type: string; data?: unknown }
export type OpsEvent = { seq: number; ops: WhiteboardOp[] }
export type ReplacedEvent = { seq: number; discarded: number }

const SETTABLE = new Set(['x', 'y', 'w', 'h', 'rotation', 'text', 'color', 'points'])

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null

const isNumber = (v: Record<string, unknown>, key: string) => typeof v[key] === 'number'

function isShape(v: unknown): v is WhiteboardShape {
  if (!isRecord(v)) return false
  if (
    typeof v.id !== 'string' ||
    typeof v.type !== 'string' ||
    typeof v.color !== 'string' ||
    !isNumber(v, 'x') ||
    !isNumber(v, 'y') ||
    !isNumber(v, 'w') ||
    !isNumber(v, 'h') ||
    !isNumber(v, 'rotation')
  )
    return false
  if (v.text !== undefined && !isSettable('text', v.text)) return false
  if (v.points !== undefined && !isSettable('points', v.points)) return false
  return true
}

function isOp(v: unknown): v is WhiteboardOp {
  if (!isRecord(v) || typeof v.op !== 'string') return false
  switch (v.op) {
    case 'add':
      return isShape(v.shape) && v.id === undefined && v.set === undefined && v.to === undefined
    case 'update':
      return (
        typeof v.id === 'string' &&
        isRecord(v.set) &&
        Object.entries(v.set).every(([key, value]) => SETTABLE.has(key) && isSettable(key, value)) &&
        v.shape === undefined &&
        v.to === undefined
      )
    case 'delete':
      return typeof v.id === 'string' && v.shape === undefined && v.set === undefined && v.to === undefined
    case 'order':
      return (
        typeof v.id === 'string' &&
        (v.to === 'front' || v.to === 'back') &&
        v.shape === undefined &&
        v.set === undefined
      )
  }
  return false
}

function isSettable(key: string, value: unknown): boolean {
  if (key === 'points') {
    return (
      Array.isArray(value) &&
      value.every((p) => Array.isArray(p) && p.length === 2 && typeof p[0] === 'number' && typeof p[1] === 'number')
    )
  }
  if (key === 'text' || key === 'color') return typeof value === 'string'
  return typeof value === 'number'
}

export const parseOpsEvent = (data: unknown): OpsEvent | null => {
  if (!isRecord(data) || typeof data.seq !== 'number' || !Array.isArray(data.ops)) return null
  const ops: WhiteboardOp[] = []
  for (const op of data.ops) {
    if (!isOp(op)) return null
    ops.push(op)
  }
  return { seq: data.seq, ops }
}

export const parseReplacedEvent = (data: unknown): ReplacedEvent | null => {
  if (!isRecord(data) || typeof data.seq !== 'number' || typeof data.discarded !== 'number') return null
  return { seq: data.seq, discarded: data.discarded }
}

export function applyOps(shapes: WhiteboardShape[], ops: WhiteboardOp[]): WhiteboardShape[] {
  let next = shapes
  for (const op of ops) {
    const i = next.findIndex((s) => s.id === (op.shape?.id ?? op.id))
    switch (op.op) {
      case 'add':
        if (op.shape && i < 0) next = [...next, { ...op.shape }]
        break
      case 'update':
        if (i >= 0 && op.set) next = next.map((s, at) => (at === i ? ({ ...s, ...op.set } as WhiteboardShape) : s))
        break
      case 'delete':
        if (i >= 0) next = next.filter((_, at) => at !== i)
        break
      case 'order':
        if (i >= 0 && (op.to === 'front' || op.to === 'back')) {
          const moved = next[i]
          next =
            op.to === 'front'
              ? [...next.filter((_, at) => at !== i), moved]
              : [moved, ...next.filter((_, at) => at !== i)]
        }
        break
    }
  }
  return next
}
