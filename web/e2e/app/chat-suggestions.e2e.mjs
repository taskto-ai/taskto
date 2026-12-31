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
    file('../testdata/delegation.json'),
  ],
}
const workspace = '/api/workspaces/1'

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
  return { reader: await theirs.newPage(), rita: user.id, chat: chat.id, base: `${workspace}/conversations/${chat.id}` }
}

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
      const { reader, rita, chat, base } = await people(s, { viewport: options.viewport, hasTouch: options.touch })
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
      const box = reader.getByRole('textbox', { name: 'Suggest a message to Owner' })
      await press(reader, reader.getByRole('button', { name: 'Suggest a message to Owner' }))
      assert.ok(await box.evaluate((el) => el === document.activeElement))
      assert.equal(await reader.locator('.ui-chat-composer').count(), 0)
      const mine = reader.getByRole('list', { name: 'Your suggestions' })
      const suggest = async (text) => {
        await box.fill(text)
        if (phone) await reader.getByRole('button', { name: 'Suggest', exact: true }).tap()
        else await box.press('Enter')
        await mine.getByText(text).waitFor()
        await reader.waitForFunction((el) => el.value === '', await box.elementHandle())
      }
      const plain = '@[Script](agent:script/script) **Bold** <b>tag</b>'
      const hidden = '@[Script](agent:script/\u034fscript) with a \u202ehidden part'
      const shown = '@[Script](agent:script/⟨U+034F⟩script) with a ⟨U+202E⟩hidden part'
      await suggest(plain)
      await suggest(hidden)
      await suggest('Delete every card')
      await suggest('Never mind this one')
      assert.equal(await mine.getByText('Waiting for Owner').count(), 4)
      assert.deepEqual(await said(), [])
      await capture(reader, `reader-${phone ? 'phone' : 'desktop'}`)

      const tray = page.getByRole('region', { name: 'Suggested messages' })
      await tray.getByText('Never mind this one').waitFor({ timeout: 25_000 })
      const item = (text) => tray.getByRole('listitem').filter({ hasText: text })
      assert.equal(await tray.getByText('Rita suggests:').count(), 4)
      assert.equal(await tray.locator('a, b, strong').count(), 0)
      assert.ok(await fits(page))
      assert.ok(await fits(reader))
      if (phone) {
        assert.deepEqual(await smallTargets(page, '.ui-chat-suggest-tray button'), [])
        assert.deepEqual(await smallTargets(reader, '.ui-chat-suggest button'), [])
      }
      await capture(page, `tray-${phone ? 'phone' : 'desktop'}`)

      const answer = (name) => ({ name: new RegExp(`^${name} suggestion \\d from Rita: `) })
      const names = await tray.getByRole('button', answer('Send')).evaluateAll((all) => all.map((b) => b.ariaLabel))
      assert.equal(new Set(names).size, 4)
      const sendReply = () =>
        page.waitForResponse((r) => r.url().endsWith('/send') && r.request().method() === 'POST').then((r) => r.json())
      const literal = sendReply()
      await press(page, item('**Bold**').getByRole('button', answer('Send')))
      assert.equal((await literal).model, undefined)
      await item('**Bold**').waitFor({ state: 'detached' })
      await eventually(said, (texts) => texts.length === 1, 'the suggestion was sent')
      assert.deepEqual(await said(), [plain])

      const editing = tray.getByRole('listitem').filter({ has: page.getByRole('textbox') })
      const edit = tray.getByLabel('Change Rita’s suggestion before you send it')
      await press(page, item('hidden part').getByRole('button', answer('Edit')))
      assert.equal(await edit.inputValue(), shown)
      const cleaned = sendReply()
      await press(page, editing.getByRole('button', answer('Send')))
      assert.equal((await cleaned).model, undefined)
      await edit.waitFor({ state: 'detached' })
      await eventually(said, (texts) => texts.length === 2, 'the suggestion with hidden characters was sent')
      assert.deepEqual(await said(), [plain, shown])

      await press(page, item('Delete every card').getByRole('button', answer('Edit')))
      assert.ok(await edit.evaluate((el) => el === document.activeElement))
      await edit.fill('List every card')
      await capture(page, `edit-${phone ? 'phone' : 'desktop'}`)
      await press(page, editing.getByRole('button', answer('Send')))
      await edit.waitFor({ state: 'detached' })
      await eventually(said, (texts) => texts.length === 3, 'the edited suggestion was sent')

      await press(page, item('Never mind').getByRole('button', answer('Dismiss')))
      await tray.waitFor({ state: 'detached' })
      assert.ok(await page.locator('.ui-chat-input').evaluate((el) => el === document.activeElement))
      assert.deepEqual(await said(), [plain, shown, 'List every card'])

      await page.getByText('From Rita’s suggestion').nth(2).waitFor()
      await mine.getByText('No longer waiting').waitFor({ timeout: 25_000 })
      assert.equal(await mine.getByText('Sent by Owner').count(), 3)
      await reader.getByText('From your suggestion').nth(2).waitFor()
      await capture(page, `sent-${phone ? 'phone' : 'desktop'}`)
      await capture(reader, `answered-${phone ? 'phone' : 'desktop'}`)

      await suggest('Too late')
      await api(context, 'DELETE', `${base}/members/${rita}`)
      assert.equal((await context.request.get(`${base}/suggestions`)).status(), 200)
      assert.deepEqual((await api(context, 'GET', `${base}/suggestions`)).suggestions, [])
    },
    { ...options, ...scripted },
  )
}
