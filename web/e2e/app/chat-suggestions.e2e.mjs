import assert from 'node:assert/strict'
import { join as pathOf } from 'node:path'
import { fileURLToPath } from 'node:url'
import { api, owner, scenario, setUp, smallTargets } from '../support.mjs'
import { eventually } from '../whiteboards.mjs'

const file = (path) => fileURLToPath(new URL(path, import.meta.url))
const scripted = {
  serverArgs: [
    '-agent',
    '-cli-workers',
    'off',
    ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
    '-agent-entry',
    file('../../../agent/dist/test-entry.js'),
    '-agent-providers',
    file('../testdata/suggestions.json'),
  ],
}
const workspace = '/api/workspaces/1'
const model = { provider: 'script', model_id: 'script-1' }

async function capture(page, name) {
  const dir = process.env.TASKTO_CHAT_CAPTURES
  if (!dir) return
  for (const colorScheme of ['light', 'dark']) {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
    await page.waitForTimeout(400)
    await page.screenshot({ path: pathOf(dir, `${name}-${colorScheme}.png`) })
  }
  await page.emulateMedia({ colorScheme: 'light' })
}

async function people(s, contextOptions) {
  await setUp(s)
  const { token } = await api(s.context, 'POST', `${workspace}/invites`, { email: 'rita@example.com', role: 'member' })
  const theirs = await s.browser.newContext({ baseURL: s.base, ...contextOptions })
  await api(theirs, 'POST', '/api/invites/accept', { token, name: 'Rita', password: owner.password })
  const { user } = await api(theirs, 'GET', '/api/me')
  const chat = await api(s.context, 'POST', `${workspace}/conversations`, {})
  await api(s.context, 'PUT', `${workspace}/conversations/${chat.id}/model`, model)
  return {
    theirs,
    reader: await theirs.newPage(),
    rita: user.id,
    chat: chat.id,
    base: `${workspace}/conversations/${chat.id}`,
  }
}

const settled = (page) =>
  page.locator('.ui-dialog').evaluate(async (el) => {
    const moving = () => el.getAnimations({ subtree: true }).filter((animation) => animation.playState === 'running')
    for (let running = moving(); running.length > 0; running = moving()) {
      await Promise.allSettled(running.map((animation) => animation.finished))
    }
  })

async function pressOn(page, target, key = 'Enter') {
  for (let i = 0; i < 80; i++) {
    if (await target.evaluate((el) => el === document.activeElement)) return page.keyboard.press(key)
    await page.keyboard.press('Tab')
  }
  assert.fail('the keyboard never reached the control')
}

const fits = (page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)

for (const [size, options] of [
  ['with the keyboard', { viewport: { width: 1280, height: 900 } }],
  ['on a phone', { viewport: { width: 390, height: 844 }, touch: true }],
]) {
  scenario(
    `a reader suggests messages and the owner sends, edits and dismisses them, ${size}`,
    async (s) => {
      const { page, context } = s
      const { theirs, reader, rita, chat, base } = await people(s, {
        viewport: options.viewport,
        hasTouch: options.touch,
      })
      const phone = Boolean(options.touch)
      const press = (on, target) => (phone ? target.tap() : pressOn(on, target))
      const said = async () =>
        (await api(context, 'GET', `${base}/messages`)).messages.filter((m) => m.role === 'user').map((m) => m.text)

      await page.goto(`/w/1/conversations/${chat}`)
      await page.getByRole('button', { name: 'Share', exact: true }).click()
      const dialog = page.getByRole('dialog', { name: 'Share this conversation' })
      await dialog.getByText(/the agent gets it only if you send it/).waitFor()
      await dialog.getByText(/the agent’s tools are off for everyone, including you/).waitFor()
      await dialog.getByText(/your skills, your cloud files and the pages of your personal browser/).waitFor()
      await dialog.getByLabel('Add a person').selectOption({ label: 'Rita' })
      await capture(page, `share-${phone ? 'phone' : 'desktop'}`)
      await dialog.getByRole('button', { name: 'Share', exact: true }).click()
      await dialog.getByRole('button', { name: 'Stop sharing with Rita' }).waitFor()
      await dialog.getByRole('button', { name: 'Done' }).click()

      await reader.goto(`/w/1/conversations/${chat}`)
      const box = reader.getByRole('textbox', { name: 'Message' })
      const mineDialog = reader.getByRole('dialog', { name: 'Suggest a message to Owner' })
      const mineButton = reader.getByRole('button', { name: 'Suggest a message to Owner' })
      await press(reader, mineButton)
      assert.ok(await box.evaluate((el) => el === document.activeElement))
      assert.equal(await reader.locator('.ui-chat-composer').count(), 0)
      assert.ok((await mineDialog.boundingBox()).width <= 640)
      const mine = mineDialog.getByRole('list', { name: 'Your suggestions' })
      const suggest = async (text) => {
        await box.fill(text)
        if (phone) await mineDialog.getByRole('button', { name: 'Suggest', exact: true }).tap()
        else await box.press('Enter')
        await mine.getByText(text, { exact: true }).waitFor()
        await reader.waitForFunction((el) => el.value === '', await box.elementHandle())
      }
      const mention = `@[Other](agent:other/script-1) ask @[Rita](user:${rita})`
      const plain = `${mention} **Bold** <b>tag</b>`
      const coded = `${mention.replace('other/', 'other/⟨U+200B⟩').replace('user:', 'user:⟨U+200B⟩')} with codes`
      const hidden = 'pay \u202ehidden part 👩‍💻'
      await box.fill('My first idea')
      await api(context, 'PATCH', base, { archived: true })
      const archivedDialog = reader.getByRole('dialog', { name: 'Your suggestions' })
      await archivedDialog.getByText(/This chat is archived.*What you wrote is kept/).waitFor({ timeout: 25_000 })
      await capture(reader, `archived-${phone ? 'phone' : 'desktop'}`)
      await reader.keyboard.press('Escape')
      await archivedDialog.waitFor({ state: 'detached' })
      assert.ok(await reader.locator('.ui-chat-transcript').evaluate((el) => el === document.activeElement))
      await api(context, 'PATCH', base, { archived: false })
      await mineButton.waitFor({ timeout: 25_000 })
      await press(reader, mineButton)
      assert.equal(await box.inputValue(), 'My first idea')

      await suggest(plain)
      await suggest(coded)
      await suggest(hidden)
      await suggest('Delete every card')
      await suggest('Never mind this one')
      assert.equal(await mine.getByText('Waiting for Owner').count(), 5)
      assert.deepEqual(await said(), [])
      await capture(reader, `reader-${phone ? 'phone' : 'desktop'}`)
      await settled(reader)
      if (phone) assert.deepEqual(await smallTargets(reader, '.ui-dialog button'), [])
      await reader.keyboard.press('Escape')
      await mineDialog.waitFor({ state: 'detached' })
      assert.ok(await mineButton.evaluate((el) => el === document.activeElement))
      await reader.getByText('5 waiting, 0 answered').first().waitFor()

      const review = page.getByRole('button', { name: 'Review', exact: true })
      await page.getByText('5 suggested messages').first().waitFor({ timeout: 25_000 })
      await capture(page, `line-${phone ? 'phone' : 'desktop'}`)
      await press(page, review)
      const tray = page.getByRole('dialog', { name: 'Suggested messages' })
      const item = (text) => tray.getByRole('listitem').filter({ hasText: text })
      assert.equal(await tray.getByText('Rita suggests:').count(), 5)
      await tray.getByText(/Mentions in a suggested message are plain text/).waitFor()
      assert.equal(await tray.locator('a, b, strong').count(), 0)
      assert.ok(await fits(page))
      assert.ok(await fits(reader))
      await settled(page)
      if (phone) assert.deepEqual(await smallTargets(page, '.ui-dialog button'), [])
      await capture(page, `tray-${phone ? 'phone' : 'desktop'}`)

      const answer = (name) => ({ name: new RegExp(`^${name} suggestion \\d from Rita: `) })
      const names = await tray.getByRole('button', answer('Send')).evaluateAll((all) => all.map((b) => b.ariaLabel))
      assert.equal(new Set(names).size, 5)
      const send = async (button) => {
        const reply = page.waitForResponse((r) => r.url().endsWith('/send') && r.request().method() === 'POST')
        await press(page, button)
        assert.equal((await (await reply).json()).model, undefined)
      }
      const expected = []
      const sent = async (text) => {
        expected.push(text)
        await eventually(said, (texts) => texts.length === expected.length, 'the suggestion was sent')
        assert.deepEqual(await said(), expected)
      }
      const mentions = async () =>
        (await api(theirs, 'GET', `${workspace}/notifications`)).notifications.filter(
          (n) => n.kind === 'conversation_mention',
        ).length
      const nothingMoved = async () => {
        const now = await api(context, 'GET', `${base}/model`)
        assert.deepEqual({ provider: now.provider, model_id: now.model_id }, model)
        assert.equal(await mentions(), 0)
      }
      await send(item('**Bold**').getByRole('button', answer('Send')))
      await item('**Bold**').waitFor({ state: 'detached' })
      await sent(plain)
      await nothingMoved()

      const editing = tray.getByRole('listitem').filter({ has: page.getByRole('textbox') })
      const edit = tray.getByLabel('Change Rita’s suggestion before you send it')
      await press(page, item('with codes').getByRole('button', answer('Edit')))
      assert.equal(await edit.inputValue(), coded)
      await edit.fill(coded.replaceAll('⟨U+200B⟩', ''))
      await send(editing.getByRole('button', answer('Send')))
      await edit.waitFor({ state: 'detached' })
      await sent(`${mention} with codes`)
      await nothingMoved()

      await item('⟨U+202E⟩').waitFor()
      await press(page, item('hidden part').getByRole('button', answer('Edit')))
      assert.equal(await edit.inputValue(), hidden)
      await send(editing.getByRole('button', answer('Send')))
      await edit.waitFor({ state: 'detached' })
      await sent(hidden)

      await press(page, item('Delete every card').getByRole('button', answer('Edit')))
      assert.ok(await edit.evaluate((el) => el === document.activeElement))
      await edit.fill(`${mention} List every card`)
      await capture(page, `edit-${phone ? 'phone' : 'desktop'}`)
      await page.keyboard.press('Escape')
      await tray.waitFor({ state: 'detached' })
      assert.ok(await review.evaluate((el) => el === document.activeElement))
      await press(page, review)
      assert.equal(await edit.inputValue(), `${mention} List every card`)
      await send(editing.getByRole('button', answer('Send')))
      await edit.waitFor({ state: 'detached' })
      await sent(`${mention} List every card`)
      await nothingMoved()

      await press(page, item('Never mind').getByRole('button', answer('Dismiss')))
      await tray.waitFor({ state: 'detached' })
      assert.ok(await page.locator('.ui-chat-input').evaluate((el) => el === document.activeElement))
      assert.deepEqual(await said(), expected)

      await page.getByText('From Rita’s suggestion').nth(3).waitFor()
      await reader.getByText('0 waiting, 5 answered').first().waitFor({ timeout: 25_000 })
      await press(reader, mineButton)
      assert.equal(await mine.getByText('No longer waiting').count(), 1)
      assert.equal(await mine.getByText('Sent by Owner').count(), 4)
      await reader.getByText('From your suggestion').nth(3).waitFor()
      await capture(page, `sent-${phone ? 'phone' : 'desktop'}`)
      await capture(reader, `answered-${phone ? 'phone' : 'desktop'}`)

      const again = page.waitForResponse((r) => r.url().endsWith('/messages') && r.request().method() === 'POST')
      await press(page, page.getByRole('button', { name: 'Answer again' }))
      assert.equal((await (await again).json()).model, undefined)
      await sent(`${mention} List every card`)
      await nothingMoved()

      const own = await api(context, 'POST', `${base}/messages`, { content: mention, request_id: 'own' })
      assert.equal(own.model?.provider, 'other')
      await eventually(mentions, (n) => n === 1, 'the owner’s own mention notifies')

      await suggest('Too late')
      await api(context, 'DELETE', `${base}/members/${rita}`)
      assert.equal((await context.request.get(`${base}/suggestions`)).status(), 200)
      assert.deepEqual((await api(context, 'GET', `${base}/suggestions`)).suggestions, [])
    },
    { ...options, ...scripted },
  )
}
