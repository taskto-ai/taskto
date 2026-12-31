import assert from 'node:assert/strict'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { test } from 'playwright/test'
import { copyTemplate } from '../prepare.mjs'

test('a database copy is a new installation and its writes stay local', async () => {
  test.skip(!!process.env.TASKTO_WEB_E2E_BIN, 'a custom binary runs its own migrations')
  const installations = new Set()
  for (const name of ['first', 'second']) {
    const dir = test.info().outputPath(name)
    copyTemplate(process.env.TASKTO_WEB_E2E_TEMPLATE, dir)
    const db = new DatabaseSync(join(dir, 'taskto.db'))
    try {
      installations.add(db.prepare('SELECT installation FROM cli_installation WHERE id = 1').get().installation)
      assert.equal(db.prepare('SELECT count(*) AS n FROM users').get().n, 0)
      db.exec('CREATE TABLE local_write (id INTEGER PRIMARY KEY)')
    } finally {
      db.close()
    }
  }
  assert.equal(installations.size, 2)
})
