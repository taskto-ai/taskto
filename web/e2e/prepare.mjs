import { execFileSync } from 'node:child_process'
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { fileURLToPath } from 'node:url'

export default function prepare() {
  // A supplied binary may have different migrations. Give it a completely empty directory.
  delete process.env.TASKTO_WEB_E2E_TEMPLATE
  if (process.env.TASKTO_WEB_E2E_BIN) return
  const dir = mkdtempSync(join(tmpdir(), 'tt-web-template-'))
  const cleanup = () => rmSync(dir, { recursive: true, force: true })
  try {
    execFileSync('go', ['run', './testdb', dir], { cwd: fileURLToPath(new URL('.', import.meta.url)) })
    const db = join(dir, 'taskto.db')
    if (existsSync(`${db}-wal`)) throw new Error('the template must be checkpointed')
    process.env.TASKTO_WEB_E2E_TEMPLATE = db
    return cleanup
  } catch (err) {
    cleanup()
    throw err
  }
}

export function copyTemplate(template, dir) {
  mkdirSync(dir, { mode: 0o700 })
  const db = join(dir, 'taskto.db')
  copyFileSync(template, db)
  // As in internal/db/dbtest, a copy still represents a separate installation.
  const copy = new DatabaseSync(db)
  try {
    copy.exec('INSERT OR REPLACE INTO cli_installation (id, installation) VALUES (1, lower(hex(randomblob(16))))')
  } finally {
    copy.close()
  }
}
