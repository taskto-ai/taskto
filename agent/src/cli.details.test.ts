import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { type CliDetails, result } from './cli.js'

const known: { sidecar: string[]; runtime: string[] } = JSON.parse(
  readFileSync(new URL('../../internal/conversations/testdata/cli_details.json', import.meta.url), 'utf8'),
)

const FIELDS: Record<keyof CliDetails, true> = {
  apps: true,
  changes: true,
  continued: true,
  files: true,
  fresh: true,
  handedOver: true,
  help: true,
  limited: true,
  outcome: true,
  reopened: true,
  tools: true,
  toolsPartial: true,
  transcript: true,
  turn: true,
  usage: true,
}

describe('the details of a CLI turn', () => {
  it('has only the fields the server decides for the readers of a shared conversation', () => {
    expect(Object.keys(FIELDS).sort()).toEqual(known.sidecar)
  })

  it('writes no field outside its type', () => {
    const { details = {} } = result(
      'done',
      'said',
      false,
      { reason: 'login', message: 'sign in' },
      [{ space: 3, app: 4 }],
      [{ kind: 'doc', change: 'created', space: 3, path: 'a.md' }],
      { input: 1, output: 1, cacheRead: 0, cacheWrite: 0 },
      [{ more: 1 }],
      true,
      'turn',
    )
    expect(Object.keys(details).filter((key) => !(key in FIELDS))).toEqual([])
    expect(Object.keys(details)).toHaveLength(8)
  })
})
