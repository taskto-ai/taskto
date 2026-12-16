import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { api, scenario, setUp } from './support.mjs'

const file = (path) => fileURLToPath(new URL(path, import.meta.url))

scenario(
  'the owner delegates three jobs, answers a child and receives one result',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const base = '/api/workspaces/1/conversations'
    const { id } = await api(context, 'POST', base, {})
    await page.goto(`/w/1/conversations/${id}`)
    const jobs = [
      { title: 'Choice', key: 'choice', prompt: 'tool:ask_question {"text":"Which colour?","options":["Blue","Red"]}' },
      {
        title: 'Draft',
        key: 'draft',
        folder: 'Launch',
        space_id: 1,
        prompt: 'tool:write_doc {"space_id":1,"path":"Launch/intro.md","content":"Welcome"}',
      },
      { title: 'Check', key: 'check', prompt: 'Check the plan' },
    ]
    const button = (name) => page.getByRole('button', { name, exact: true })
    await button('Allow child conversations for this message').click()
    await page.getByPlaceholder('Message the agent').fill(`delegate-many:${JSON.stringify(jobs)}`)
    await button('Send').click()
    await page.locator('.ui-chat-ask').getByText('Which colour?', { exact: true }).waitFor({ timeout: 45000 })
    await button('Later').click()
    await button('Answer Choice').click()
    await button('Blue').click()
    await page.getByText('Combined results (3)', { exact: true }).waitFor({ timeout: 45000 })
    assert.equal(await page.locator('.ui-chat-children').count(), 1)
    await page.locator('.ui-chat-children').getByText('echo: Blue').waitFor()
    await page.getByText('Changed files (1)', { exact: true }).click()
    await page.locator('.ui-chat-children li').getByText('Launch/intro.md').waitFor()
    await page.waitForFunction(() => document.querySelectorAll('.ui-chat-nested').length === 3)
    await page.locator('.ui-chat-children').getByRole('link', { name: 'Choice' }).click()
    await page.locator('.ui-chat-parent a').click()
    await page.getByText('Combined results (3)', { exact: true }).waitFor()
    await page.reload()
    await page.getByText('Combined results (3)', { exact: true }).waitFor()
    assert.equal(await page.locator('.ui-chat-children').count(), 1)
  },
  {
    serverArgs: [
      '-agent',
      ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
      '-agent-entry',
      file('../../agent/dist/test-entry.js'),
      '-agent-providers',
      file('./testdata/delegation.json'),
    ],
  },
)
