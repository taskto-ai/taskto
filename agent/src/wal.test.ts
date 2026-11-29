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
    return {
      measure: (run: () => number) => ({ left: run(), ms: 0 }),
      now: () => clock,
      pause: (ms: number) => {
        clock += ms
      },
    }
  }

  it('truncates on a connection of its own, which a retry after the rows are gone does', () => {
    const { writer, reader } = fixture()
    try {
      expect(() => truncateWalAt(path, 100, steady())).toThrow(WalBusyError)
      expect(log()).toContain(WORD)
      reader.exec('COMMIT')
      truncateWalAt(path, 100, steady())
      expect(log()).not.toContain(WORD)
    } finally {
      reader.close()
      writer.close()
    }
  })
})
