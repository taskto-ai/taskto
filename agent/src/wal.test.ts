import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { truncateWal, truncateWalAt, WalBusyError } from './purge.js'

const WORD = 'doomed-marmalade-7731'

describe('truncateWal', () => {
  let dir: string
  let path: string
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-wal-'))
    path = join(dir, 'x.db')
  })
  afterEach(() => rmSync(dir, { recursive: true, force: true }))

  const log = () => {
    try {
      return readFileSync(`${path}-wal`).toString('latin1')
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === 'ENOENT') return ''
      throw error
    }
  }

  const fixture = () => {
    const writer = new DatabaseSync(path, { timeout: 100 })
    writer.exec('PRAGMA journal_mode = WAL')
    writer.exec('PRAGMA wal_autocheckpoint = 0')
    writer.exec('CREATE TABLE entries (id INTEGER PRIMARY KEY, text TEXT)')
    writer.prepare('INSERT INTO entries (text) VALUES (?)').run(WORD)
    const reader = new DatabaseSync(path, { timeout: 100 })
    reader.exec('BEGIN')
    reader.prepare('SELECT count(*) FROM entries').get()
    writer.exec('DELETE FROM entries')
    return { writer, reader }
  }

  it('says it is not done while a reader holds the log, and empties it once none does', () => {
    const { writer, reader } = fixture()
    try {
      expect(() => truncateWal(writer)).toThrow(WalBusyError)
      expect(log()).toContain(WORD)
      reader.exec('COMMIT')
      truncateWal(writer)
      expect(log()).not.toContain(WORD)
    } finally {
      reader.close()
      writer.close()
    }
  })

  const steady = () => {
    let clock = 0
    const seen = { measured: 0, paused: 0, reads: 0, clock: () => clock }
    return {
      seen,
      hooks: {
        measure: (run: () => number) => {
          seen.measured++
          return { left: run(), ms: 0 }
        },
        now: () => {
          seen.reads++
          return clock
        },
        pause: (ms: number) => {
          seen.paused++
          clock += ms
        },
      },
    }
  }

  it('truncates on a connection of its own, which a retry after the rows are gone does', () => {
    const { writer, reader } = fixture()
    try {
      const held = steady()
      expect(() => truncateWalAt(path, 100, held.hooks)).toThrow(WalBusyError)
      expect(log()).toContain(WORD)
      expect(held.seen.measured).toBeGreaterThan(0)
      expect(held.seen.paused).toBeGreaterThan(0)
      expect(held.seen.clock()).toBeGreaterThan(0)
      expect(held.seen.reads).toBeGreaterThan(held.seen.paused)
      reader.exec('COMMIT')
      const free = steady()
      truncateWalAt(path, 100, free.hooks)
      expect(free.seen.measured).toBe(2)
      expect(log()).not.toContain(WORD)
    } finally {
      reader.close()
      writer.close()
    }
  })
})
