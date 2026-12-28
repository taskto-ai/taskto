import assert from 'node:assert/strict'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { delimiter, join } from 'node:path'
import { after } from 'node:test'
import { fileURLToPath } from 'node:url'
import { api, holdReply, owner, scenario, setUp } from '../support.mjs'

const penguin = fileURLToPath(new URL('../testdata/penguin.svg', import.meta.url))
const tools = mkdtempSync(join(tmpdir(), 'tt-fake-cli-'))
const MOVING_GIF =
  'R0lGODlhMAAgAPAAAP8AAAAAACH/C05FVFNDQVBFMi4wAwEAAAAh+QQACgAAACwAAAAAMAAgAAACJoSPqcvtD6OctNqLs968+w+G4kiW5omm6sq27gvH8kzX9o3n+l0AACH5BAAKAAAALAAAAAAwACAAgAAA/wAAAAImhI+py+0Po5y02ouz3rz7D4biSJbmiabqyrbuC8fyTNf2jef6XQAAOw=='
const MOVING_SVG =
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 32"><style>@keyframes blink{50%{fill:#00f}}</style><rect style="animation:blink .2s steps(1) infinite!important" fill="#f00" width="48" height="32"/></svg>'
const claude = `#!/bin/sh
if [ "$1" = auth ]; then echo '{"loggedIn":true,"authMethod":"claude.ai"}'; exit 0; fi
session=
while [ $# -gt 0 ]; do
  case "$1" in
    --session-id|--resume) session="$2"; shift ;;
    --version) echo '2.0.0 (Claude Code)'; exit 0 ;;
  esac
  shift
done
[ -n "$session" ] || exit 2
asked=$(cat)
mkdir -p 'files/My files/drawings'
name=penguin
text='I drew a penguin.'
case "$asked" in *'in your answer'*) name=second; text='Here: ![A happy penguin](drawings/second.svg) Done.' ;; esac
case "$asked" in
  *'that move'*) cp '${tools}'/moving.* 'files/My files/drawings/' ;;
  *) cp '${penguin}' "files/My files/drawings/$name.svg" ;;
esac
echo '{"type":"system","subtype":"init","session_id":"'"$session"'","model":"fake"}'
echo '{"type":"assistant","session_id":"'"$session"'","parent_tool_use_id":null,"message":{"role":"assistant","model":"fake","content":[{"type":"text","text":"'"$text"'"}]}}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"'"$text"'","session_id":"'"$session"'","usage":{"input_tokens":1,"output_tokens":1}}'
`

writeFileSync(join(tools, 'moving.gif'), Buffer.from(MOVING_GIF, 'base64'))
writeFileSync(join(tools, 'moving.svg'), MOVING_SVG)
writeFileSync(join(tools, 'claude'), claude, { mode: 0o755 })
after(() => rmSync(tools, { recursive: true, force: true }))

const workspace = '/api/workspaces/1'

async function looks(page, image, enough) {
  const seen = new Set()
  for (let shot = 0; shot < 12 && seen.size < enough; shot++) {
    seen.add((await image.screenshot()).toString('base64'))
    await page.waitForTimeout(60 + 17 * shot)
  }
  return seen.size
}

scenario(
  'saved pictures: a drawing the coding agent saves is shown under its reply, as it was saved, to its owner alone',
  async (s) => {
    const { page, context, messages } = s
    await setUp(s)
    const account = await api(context, 'POST', '/api/me/cli-accounts/claude/check', { node_id: null })
    assert.equal(account.state, 'connected')
    const chat = await api(context, 'POST', `${workspace}/conversations`, {
      model: { provider: 'cli-claude', model_id: 'default' },
    })
    const reads = []
    page.on('request', (r) => r.url().includes('/drawings/penguin.svg?') && reads.push(new URL(r.url())))
    await page.goto(`/w/1/conversations/${chat.id}`)
    await page.getByLabel('Message', { exact: true }).fill('Draw me a penguin and save it')
    await page.getByRole('button', { name: 'Send', exact: true }).click()

    const picture = page
      .getByRole('region', { name: 'Pictures saved in this reply' })
      .getByRole('img', { name: 'Picture penguin.svg' })
    await picture.waitFor({ timeout: 60_000 })
    assert.ok(await picture.evaluate((img) => img.complete && img.naturalWidth > 0))
    const drawn = await picture.getAttribute('src')
    assert.match(drawn, /^data:image\/svg\+xml;base64,/)
    assert.equal(await page.locator('.ui-chat-column details[open]').count(), 0)

    const [read] = reads
    assert.match(read.search, /^\?raw=true&at=[0-9a-f]{40}&version=[0-9a-f]{40}$/)
    const { version } = await api(context, 'GET', `${read.pathname}?metadata=true`)
    assert.equal(read.searchParams.get('version'), version)
    await api(context, 'PUT', read.pathname, {
      content_base64: Buffer.from('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 9 9"/>').toString('base64'),
      base_version: version,
    })
    const held = await holdReply(page, 'GET', /\/drawings\/penguin\.svg\?/)
    await page.reload()
    await held.waitForHeld()
    const frame = page.locator('.ui-chat-picture')
    const loading = await frame.boundingBox()
    assert.equal(await picture.count(), 0)
    held.release()
    await picture.waitFor()
    const shown = await frame.boundingBox()
    assert.deepEqual([shown.width, shown.height], [loading.width, loading.height])
    assert.equal(await picture.getAttribute('src'), drawn)

    await page.getByLabel('Message', { exact: true }).fill('Draw another and show it in your answer')
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    const inline = page.locator('.ui-chat-markdown').getByRole('img', { name: 'A happy penguin' })
    await inline.waitFor({ timeout: 60_000 })
    assert.equal(await page.locator('.ui-chat-picture').count(), 2)

    await page.getByLabel('Message', { exact: true }).fill('Now two that move')
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    const moving = ['moving.gif', 'moving.svg'].map((name) => page.getByRole('img', { name: `Picture ${name}` }))
    for (const image of moving) {
      await image.waitFor({ timeout: 60_000 })
      assert.equal(await looks(page, image, 2), 2)
    }
    const before = await moving[1].getAttribute('src')
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await page.locator(`img[alt="Picture moving.svg"][src="${before}"]`).waitFor({ state: 'detached' })
    for (const image of moving) {
      await image.waitFor()
      assert.equal(await looks(page, image, 2), 1)
    }
    await page.emulateMedia({ reducedMotion: 'no-preference' })

    const size = page.viewportSize()
    await page.setViewportSize({ width: size.width, height: 400 })
    const first = frame.first()
    const drawings = first.locator('img')
    await moving[1].scrollIntoViewIfNeeded()
    await drawings.waitFor({ state: 'detached' })
    const away = await first.boundingBox()
    await first.scrollIntoViewIfNeeded()
    await drawings.waitFor()
    const back = await first.boundingBox()
    assert.deepEqual([away.width, away.height], [back.width, back.height])
    await page.setViewportSize(size)

    const invite = await api(context, 'POST', `${workspace}/invites`, { email: 'bob@example.com', role: 'member' })
    const bob = await s.browser.newContext({ baseURL: s.base })
    await api(bob, 'POST', '/api/invites/accept', { token: invite.token, name: 'Bob', password: owner.password })
    assert.equal((await context.request.get(read.href)).status(), 200)
    assert.equal((await bob.request.get(read.href)).status(), 404)
    assert.equal((await bob.request.get(`${workspace}/conversations/${chat.id}/messages`)).status(), 404)

    await page.getByRole('link', { name: 'Open penguin.svg in Files & Docs' }).click()
    await page.waitForURL(/\/w\/1\/knowledge\//)
    assert.deepEqual(
      messages.filter((m) => m.startsWith('pageerror')),
      [],
    )
  },
  {
    serverArgs: [
      '-agent',
      '-cli-workers',
      'local',
      ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
    ],
    serverEnv: { PATH: `${tools}${delimiter}${process.env.PATH}` },
  },
)
