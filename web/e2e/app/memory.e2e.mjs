import assert from 'node:assert/strict'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { api, scenario, setUp } from '../support.mjs'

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
const spaced = 'Signs as 👩‍💻  Ana,   never می‌خواهم'
const workspace = '/api/workspaces/1'

scenario(
  'memory: a proposed note is edited and approved, reaches the next chat, and is gone from the one after it is deleted',
  async (s) => {
    const { page, context } = s
    await setUp(s)

    await page.goto('/w/1/settings/memory')
    const toggle = page.getByRole('switch', { name: 'Use notes in new chats' })
    await toggle.waitFor()
    assert.equal(await toggle.isChecked(), false)
    await toggle.click()
    await page.getByText('No notes yet.').waitFor()
    assert.equal((await api(context, 'GET', `${workspace}/memory`)).enabled, true)

    const replies = async (id) =>
      (await api(context, 'GET', `${workspace}/conversations/${id}/messages`)).messages.filter(
        (m) => m.role === 'assistant' && m.text,
      )
    const say = async (id, text) => {
      const before = (await replies(id)).length
      await page.getByPlaceholder('Message the agent').fill(text)
      await page.getByRole('button', { name: 'Send', exact: true }).click()
      const deadline = Date.now() + 60_000
      while (Date.now() < deadline) {
        const now = await replies(id)
        if (now.length > before) return now.at(-1).text
        await delay(200)
      }
      assert.fail(`no reply to ${text}`)
    }
    const chat = async () => {
      const made = await api(context, 'POST', `${workspace}/conversations`, { defaults: 'all' })
      await page.goto(`/w/1/conversations/${made.id}`)
      await page.getByPlaceholder('Message the agent').waitFor()
      return made.id
    }
    const propose = (text) => `tool:propose_memory ${JSON.stringify({ text })}`
    const notes = async () => (await api(context, 'GET', `${workspace}/memory`)).notes

    const first = await chat()
    await say(first, propose('Prefers green'))
    const card = page.getByRole('region', { name: 'Proposed note' })
    await card.getByText('Prefers green').waitFor()
    await card.getByRole('button', { name: 'No', exact: true }).click()
    await card.getByText('Not remembered').waitFor()

    await say(first, propose(spaced))
    const shown = card.last().getByRole('blockquote')
    await shown.waitFor()
    assert.equal(await shown.innerText(), spaced)
    await card.last().getByRole('button', { name: 'Remember' }).click()
    await card.last().getByText('Remembered for your later chats').waitFor()
    assert.equal(await shown.innerText(), spaced)
    const [kept] = await notes()
    assert.equal(kept.text, spaced)
    await page.goto('/w/1/settings/memory')
    assert.equal(await page.locator('.memory-note').innerText(), spaced)
    await page.getByRole('button', { name: /^Delete Signs/ }).click()
    assert.equal(await page.locator('.memory-quote').innerText(), spaced)
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete', exact: true }).click()
    await page.getByText('No notes yet.').waitFor()
    await page.goto(`/w/1/conversations/${first}`)

    await say(first, propose('Quotes are in euros'))
    await card.last().getByText('Quotes are in euros').waitFor()
    assert.deepEqual(await notes(), [])
    await card.last().getByRole('button', { name: 'Edit' }).click()
    await card.last().getByRole('textbox', { name: 'Note' }).fill('Quotes are in euros, without cents')
    await card.last().getByRole('button', { name: 'Remember' }).click()
    await card.last().getByText('Remembered for your later chats').waitFor()
    await page.reload()
    await card.last().getByText('Quotes are in euros, without cents').waitFor()
    await card.first().getByText('Not remembered').waitFor()
    assert.deepEqual(
      (await notes()).map((n) => [n.text, n.conversation.id]),
      [['Quotes are in euros, without cents', first]],
    )
    assert.doesNotMatch(await say(first, 'context'), /without cents"\]/)

    const second = await chat()
    const seen = await say(second, 'context')
    assert.match(seen, /<saved_notes>\s*\["Quotes are in euros, without cents"\]\s*<\/saved_notes>/)
    assert.doesNotMatch(seen, /green/)
    await page.getByRole('button', { name: 'More' }).last().click()
    await page.getByRole('menuitem', { name: 'Notes at the start' }).click()
    const started = page.getByRole('dialog', { name: 'Notes this chat started with' })
    await started.getByText('Quotes are in euros, without cents').waitFor()
    await page.keyboard.press('Escape')

    await page.goto('/w/1/settings/memory')
    const row = page.getByRole('listitem').filter({ hasText: 'Quotes are in euros, without cents' })
    await row.getByRole('link').waitFor()
    await row.getByRole('button', { name: /^Delete/ }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete', exact: true }).click()
    await page.getByText('No notes yet.').waitFor()

    const third = await chat()
    assert.doesNotMatch(await say(third, 'context'), /saved_notes|euros|green/)
    await page.goto(`/w/1/conversations/${second}`)
    await page.getByPlaceholder('Message the agent').waitFor()
    const later = await say(second, 'context')
    const sent = later.replaceAll(seen, '')
    assert.match(sent, /^context: user=context \| /)
    assert.doesNotMatch(sent, /saved_notes|euros/)
  },
  scripted,
)
