import assert from 'node:assert/strict'
import { createServer } from 'node:net'
import { test } from 'node:test'
import { startServer } from '../support.mjs'

async function holdPort() {
  const holder = createServer()
  await new Promise((resolve) => holder.listen(0, '127.0.0.1', resolve))
  return { port: holder.address().port, release: () => new Promise((resolve) => holder.close(resolve)) }
}

test('a server whose port was taken before it could listen starts on another one', { timeout: 120_000 }, async () => {
  const taken = await holdPort()
  const next = await holdPort()
  const picks = [
    async () => taken.port,
    async () => {
      await next.release()
      return next.port
    },
  ]
  let server
  try {
    server = await startServer({ publicUrl: true, pickPort: () => picks.shift()() })
    assert.equal(server.base, `http://127.0.0.1:${next.port}`)
    assert.equal((await fetch(`${server.base}/healthz`)).status, 200)
  } finally {
    await server?.stop()
    await taken.release()
    if (picks.length) await next.release()
  }
})
