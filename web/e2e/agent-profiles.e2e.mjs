import assert from 'node:assert/strict'
import { once } from 'node:events'
import { readFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import JSZip from 'jszip'
import { api, owner, scenario, setUp, smallTargets } from './support.mjs'

const file = (path) => fileURLToPath(new URL(path, import.meta.url))
const scripted = {
  serverArgs: [
    '-agent',
    '-cli-workers',
    'off',
    ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
    '-agent-entry',
    file('../../agent/dist/test-entry.js'),
    '-agent-providers',
    file('./testdata/delegation.json'),
  ],
}
const workspace = '/api/workspaces/1'
const personal = '/api/me/workspaces/1'
const chats = `${workspace}/conversations`

async function fixtures(s) {
  await setUp(s)
  const admin = s.context
  const invite = await api(admin, 'POST', `${workspace}/invites`, { email: 'member@example.com', role: 'member' })
  const member = await s.browser.newContext({ baseURL: s.base })
  await api(member, 'POST', '/api/invites/accept', { token: invite.token, name: 'Member', password: owner.password })
  const { user } = await api(member, 'GET', '/api/me')
  const space = await api(admin, 'POST', `${workspace}/spaces`, { name: 'Sales' })
  const team = `${workspace}/spaces/${space.id}`
  await api(admin, 'POST', `${team}/members`, { user_id: user.id, role: 'viewer' })
  const skill = (context, base, name, body) =>
    api(context, 'POST', `${base}/skills`, { name, title: name, description: 'For proposals', body })
  const tone = await skill(member, personal, 'sales-tone', 'Keep the proposal short.')
  const rate = await skill(admin, team, 'sales-rate', 'Ask for the unit price.')
  const terms = await skill(admin, workspace, 'sales-terms', 'Confirm the currency.')
  member.setDefaultTimeout(15000)
  return { admin, member, user, team, tone, rate, terms }
}

async function turn(context, id, content) {
  const path = `${chats}/${id}`
  const { submission_id } = await api(context, 'POST', `${path}/messages`, { content })
  const deadline = Date.now() + 45000
  while (Date.now() < deadline) {
    const { status } = await api(context, 'GET', `${path}/submissions/${submission_id}/reply`)
    if (status === 'ready') {
      const { messages } = await api(context, 'GET', `${path}/messages`)
      assert.equal(messages.at(-1).role, 'assistant')
      return messages.at(-1).text
    }
    assert.equal(status, 'pending')
    await delay(200)
  }
  assert.fail(`No reply to submission ${submission_id}`)
}

async function checkPicker(context, id, expected) {
  const { skills } = await api(context, 'GET', `${personal}/skills/available?conversation=${id}`)
  const names = expected.map((skill) => skill.name)
  assert.deepEqual(
    skills.map((skill) => skill.id),
    expected.map((skill) => skill.id),
  )
  const page = await context.newPage()
  await page.goto(`/w/1/conversations/${id}`)
  const composer = page.getByRole('combobox', { name: 'Message' })
  await composer.fill('/')
  const options = page.getByRole('listbox', { name: 'Skills' }).getByRole('option')
  if (names.length) await options.first().waitFor()
  else await page.getByText(/You have no skills yet/).waitFor()
  assert.deepEqual(
    (await options.allTextContents()).map((text) => text.match(/\/(sales-[\w-]+)/)?.[1]),
    names,
  )
  await composer.fill('')
  await page.close()
}

async function checkSkills(context, id, expected, profile) {
  const prompt = await turn(context, id, 'system')
  await checkPicker(context, id, expected)
  assert.match(prompt, /^system:/)
  if (profile) {
    assert.ok(prompt.includes(`User guidance for “${profile.title}”`))
    assert.ok(prompt.includes(profile.instructions))
    if (expected.length) assert.ok(prompt.indexOf(profile.instructions) < prompt.indexOf('- sales-'))
  } else assert.doesNotMatch(prompt, /User guidance for/)
  const labels = { user: 'yours', space: 'space', workspace: 'workspace', folder: 'folder' }
  assert.deepEqual(
    [...prompt.matchAll(/^- (sales-[\w-]+) \((\w+)\)/gm)].map((match) => match.slice(1)),
    expected.map(({ name, scope }) => [name, labels[scope]]),
  )
  const reply = await turn(context, id, 'tool:list_skills {}')
  assert.match(reply, /^finished list_skills: /)
  const listed = JSON.parse(reply.slice('finished list_skills: '.length))
  assert.deepEqual(
    listed.skills.map(({ name, scope }) => [name, scope]),
    expected.map(({ name, scope }) => [name, scope]),
  )
}

async function bindFolder(admin, team, id) {
  const path = 'Quotes/.agents/skills/sales-rate/SKILL.md'
  const body = 'Use the rate for this folder.'
  await api(admin, 'PUT', `${team}/docs/${path}`, { content: body })
  const route = `${team}/folder-skills`
  const [source] = await api(admin, 'GET', route)
  assert.equal(source.origin, path)
  const pin = { path, digest: source.digest }
  await api(admin, 'POST', route, { ...pin, enabled: true })
  await api(admin, 'POST', route, { ...pin, conversation: id })
  const [approved] = await api(admin, 'GET', route)
  assert.ok(approved.id < 0)
  return approved
}

const readRate = 'tool:read_skill {"name":"sales-rate"}'

scenario(
  'a standard chat starts in a workspace without skills',
  async (s) => {
    await setUp(s)
    const chat = await api(s.context, 'POST', chats, {})
    assert.equal(chat.agent, undefined)
    await checkSkills(s.context, chat.id, [])
  },
  scripted,
)

scenario(
  'standard assistant checks skill access again after a team member leaves',
  async (s) => {
    const { admin, member, team, user, tone, rate, terms } = await fixtures(s)
    const chat = await api(member, 'POST', chats, {})
    assert.equal(chat.agent, undefined)
    await checkSkills(member, chat.id, [tone, rate, terms])
    assert.match(await turn(member, chat.id, readRate), /Ask for the unit price/)
    await api(admin, 'DELETE', `${team}/members/${user.id}`)
    await checkSkills(member, chat.id, [tone, terms])
    assert.match(await turn(member, chat.id, readRate), /^finished read_skill: error: skill not found/)
  },
  scripted,
)

scenario(
  'standard assistant gives an approved folder skill priority only in its bound chat',
  async (s) => {
    const { admin, team, user, rate, terms } = await fixtures(s)
    const bound = await api(admin, 'POST', chats, {})
    const other = await api(admin, 'POST', chats, {})
    const pin = await bindFolder(admin, team, bound.id)
    const refused = await admin.request.put(`${chats}/${bound.id}/members/${user.id}`, { data: { role: 'viewer' } })
    assert.equal(refused.status(), 409)
    assert.equal((await refused.json()).code, 'conversation_private_attachments')
    await checkSkills(admin, bound.id, [pin, terms])
    assert.match(await turn(admin, bound.id, readRate), /Use the rate for this folder/)
    await checkSkills(admin, other.id, [rate, terms])
    assert.match(await turn(admin, other.id, readRate), /Ask for the unit price/)
  },
  scripted,
)

scenario(
  'a second account can read, post and copy a standard chat, then loses the original',
  async (s) => {
    const { admin, member, user, tone, rate, terms } = await fixtures(s)
    const { id } = await api(admin, 'POST', chats, {})
    const path = `${chats}/${id}`
    const share = `${path}/members/${user.id}`
    assert.equal(await turn(admin, id, 'Draft a quote'), 'echo: Draft a quote')
    await api(admin, 'PUT', share, { role: 'viewer' })
    assert.equal((await api(member, 'GET', path)).role, 'viewer')
    const refused = await member.request.post(`${path}/messages`, { data: { content: 'Check the terms' } })
    assert.equal(refused.status(), 403)
    assert.equal((await refused.json()).code, 'conversation_read_only')
    await api(admin, 'PUT', share, { role: 'participant' })
    assert.equal((await api(member, 'GET', path)).role, 'participant')
    assert.match(await turn(member, id, 'Check the terms'), /Check the terms$/)
    const copy = await api(member, 'POST', `${path}/copy`, {})
    assert.equal(copy.role, 'owner')
    assert.equal(copy.agent, undefined)
    await api(admin, 'DELETE', share)
    assert.equal((await member.request.get(path)).status(), 404)
    const page = await member.newPage()
    await page.goto(`/w/1/conversations/${copy.id}`)
    await page.getByText('Draft a quote', { exact: true }).first().waitFor()
    await page.close()
    await checkSkills(member, copy.id, [tone, rate, terms])
    await checkPicker(admin, id, [])
    await checkSkills(admin, id, [rate, terms])
  },
  scripted,
)

const choices = async (context) => (await api(context, 'GET', `${workspace}/agents/available`)).agents
const button = (page, name) => page.getByRole('button', { name, exact: true })
const field = (page, name) => page.getByRole('textbox', { name, exact: true })
const settings = '/w/1/settings/agent-profiles'

scenario(
  'the Agents link opens the right editor in Settings and Workspace admin',
  async (s) => {
    const { page } = s
    await setUp(s)
    for (const [area, audience] of [
      ['settings', 'Personal'],
      ['admin', 'Company'],
    ]) {
      await page.goto(`/w/1/${area}/providers`)
      const tabs = page.getByRole('navigation', { name: 'AI and voice' })
      const agents = tabs.getByRole('link', { name: 'Agents', exact: true })
      const path = `/w/1/${area}/agent-profiles`
      assert.equal(await agents.getAttribute('href'), path)
      await agents.tap()
      await page.waitForURL(path)
      await page
        .getByRole('region', { name: audience, exact: true })
        .getByRole('button', { name: 'New agent' })
        .waitFor()
      assert.equal(await agents.getAttribute('aria-current'), 'page')
    }
  },
  { touch: true, viewport: { width: 320, height: 844 } },
)

async function checkArchive(context, path, expected, excluded = []) {
  const { download } = await api(context, 'POST', path, {})
  const response = await context.request.get(download)
  assert.equal(response.status(), 200)
  const archive = await JSZip.loadAsync(await response.body())
  const manifest = JSON.parse(await archive.file('manifest.json').async('string'))
  assert.equal(manifest.counts.agents, Object.values(expected).flat().length)
  assert.deepEqual(
    archive
      .file(/(^|\/)agents\.json$/)
      .map((entry) => entry.name)
      .sort(),
    Object.keys(expected).sort(),
  )
  for (const [name, agents] of Object.entries(expected)) {
    const saved = JSON.parse(await archive.file(name).async('string'))
    assert.deepEqual(saved.agents, agents)
  }
  for (const entry of archive.file(/./)) {
    const text = await entry.async('string')
    for (const marker of excluded) assert.ok(!text.includes(marker), `Unexpected ${marker} in ${entry.name}`)
  }
  return archive
}

for (const locale of ['en', 'pt-BR']) {
  const pt = locale === 'pt-BR'
  const labels = JSON.parse(readFileSync(file(`../src/i18n/locales/${locale}/settings/agents.json`), 'utf8')).settings
    .agents
  for (const touch of [false, true]) {
    for (const theme of ['light', 'dark']) {
      scenario(
        `starters in an empty workspace, ${locale}, ${theme}, ${touch ? 'touch' : 'desktop'}`,
        async (s) => {
          const { page, context } = s
          await setUp(s)
          await api(context, 'PATCH', '/api/me', { locale })
          await page.evaluate((mode) => localStorage.setItem('taskto.theme', mode), theme)
          await page.goto(settings)
          const dialog = page.getByRole('dialog')
          const instructions = field(dialog, pt ? 'Instruções' : 'Instructions')
          const start = async (title) => {
            await button(page, labels.add).click()
            await button(dialog, title).click()
            await instructions.waitFor()
            assert.equal(await page.locator('html').getAttribute('data-theme'), theme)
            assert.equal(await dialog.evaluate((el) => el.contains(document.activeElement)), true)
            assert.equal(await dialog.getByRole('combobox').inputValue(), 'all')
            assert.ok((await dialog.textContent()).includes(labels.userAudience))
            assert.equal(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth), true)
            if (touch) {
              await dialog.evaluate((el) => Promise.all(el.getAnimations().map((animation) => animation.finished)))
              assert.deepEqual(await smallTargets(page, 'dialog button, dialog .ui-segment, dialog select'), [])
            }
          }
          for (const key of ['sales', 'support', 'hr', 'project', 'personalPlan']) {
            const starter = labels[key]
            await start(starter.title)
            assert.equal(await instructions.inputValue(), starter.instructions)
            await button(dialog, pt ? 'Prévia' : 'Preview').click()
            await dialog.locator('strong').first().waitFor()
            await button(dialog, pt ? 'Cancelar' : 'Cancel').click()
          }
          assert.deepEqual(await choices(context), [])
          assert.deepEqual((await api(context, 'GET', `${personal}/agents`)).agents, [])
          await checkArchive(context, `${workspace}/export`, {})
          await start(labels.sales.title)
          await button(dialog, labels.save).click()
          await button(page, `${pt ? 'Nova conversa' : 'New chat'} ${labels.sales.title}`).click()
          await button(
            page,
            `${pt ? 'Escolha um agente, atual' : 'Choose an agent, currently'} ${labels.sales.title}`,
          ).waitFor()
          const { agents } = await api(context, 'GET', `${personal}/agents`)
          assert.equal(agents.length, 1)
          const [profile] = agents
          assert.equal(profile.instructions, labels.sales.instructions)
          assert.deepEqual(profile.skill_ids, [])
          assert.equal(profile.skills_mode, 'all')
          const question = pt ? 'Faça um orçamento para dez licenças.' : 'Draft a quote for ten seats.'
          await page.getByRole('combobox', { name: pt ? 'Mensagem' : 'Message' }).fill(question)
          const created = page.waitForResponse((r) => r.url() === s.base + chats && r.request().method() === 'POST')
          await button(page, pt ? 'Enviar' : 'Send').click()
          const response = await created
          assert.equal(response.request().postDataJSON().agent_id, profile.id)
          const { id } = await response.json()
          await page.getByText(`echo: ${question}`, { exact: true }).waitFor()
          assert.equal((await api(context, 'GET', `${chats}/${id}`)).agent.instructions, profile.instructions)
          const prompt = await turn(context, id, 'system')
          assert.ok(prompt.includes(profile.instructions))
          assert.match(prompt, pt ? /Peça os dados que faltarem/ : /Ask for any missing quantities, prices or terms/)
          assert.doesNotMatch(prompt, /read_skill/)
        },
        { ...scripted, touch, viewport: touch ? { width: 320, height: 720 } : undefined },
      )
    }
  }
}

const draft = (name, selected) => ({
  name,
  title: `Writer for ${name}`,
  description: 'Sales proposals',
  instructions: `Follow the private format for ${name}.`,
  ...(selected && { skills_mode: 'selected', skill_ids: selected.map(({ id }) => id) }),
})

async function recordedModel(admin, run) {
  const inputs = []
  const server = createServer(async (request, response) => {
    if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
      response.writeHead(404).end()
      return
    }
    const chunks = []
    for await (const chunk of request) chunks.push(chunk)
    inputs.push(JSON.parse(Buffer.concat(chunks)).messages)
    response.writeHead(200, { 'Content-Type': 'text/event-stream' })
    for (const delta of [{ role: 'assistant', content: 'Draft ready.' }, {}]) {
      const choice = { index: 0, delta, finish_reason: delta.content ? null : 'stop' }
      const payload = {
        id: 'chatcmpl-test',
        object: 'chat.completion.chunk',
        created: 0,
        model: 'test',
        choices: [choice],
      }
      response.write(`data: ${JSON.stringify(payload)}\n\n`)
    }
    response.end('data: [DONE]\n\n')
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  try {
    const { provider } = await api(admin, 'POST', `${workspace}/providers`, {
      name: 'recorder',
      display_name: 'Recorder',
      base_url: `http://127.0.0.1:${server.address().port}/v1`,
      api_key: 'synthetic-test-only',
      models: [{ id: 'test' }],
    })
    await run({ provider, model_id: 'test' }, async (actor, id, message) => {
      const count = inputs.length
      assert.equal(await turn(actor, id, message), 'Draft ready.')
      assert.equal(inputs.length, count + 1)
      return JSON.stringify(inputs.at(-1))
    })
  } finally {
    server.close()
  }
}

async function checkGuest(guest, id, role, profile) {
  const path = `${chats}/${id}`
  const detail = await api(guest, 'GET', path)
  const list = await api(guest, 'GET', `${chats}?shared=true`)
  const row = list.conversations.find((chat) => chat.id === id)
  for (const chat of [row, detail]) {
    assert.equal(chat.role, role)
    assert.equal(chat.agent, undefined)
    assert.ok(!JSON.stringify(chat).includes(profile.title))
  }
  const page = await guest.newPage()
  await page.goto(`/w/1/conversations/${id}`)
  await page.getByText('Initial question', { exact: true }).first().waitFor()
  assert.equal(await page.getByRole('button', { name: /Saved agent details|Choose an agent/ }).count(), 0)
  assert.ok(!(await page.locator('body').textContent()).includes(profile.title))
  await page.close()
  const copy = await api(guest, 'POST', `${path}/copy`, {})
  assert.equal(copy.role, 'owner')
  assert.equal(copy.agent, undefined)
  assert.equal((await api(guest, 'GET', `${chats}/${copy.id}`)).agent, undefined)
  const { messages } = await api(guest, 'GET', `${chats}/${copy.id}/messages`)
  assert.ok(messages.some(({ text }) => text.includes('Initial question')))
  assert.ok(!JSON.stringify(messages).includes(profile.instructions))
  return copy
}

for (const scope of ['user', 'space', 'workspace']) {
  scenario(
    `a ${scope} profile stays private across sharing, copying and deletion`,
    async (s) => {
      const { admin, member, team, user, rate, terms } = await fixtures(s)
      const base = { user: personal, space: team, workspace }[scope]
      const selected = scope === 'workspace' ? terms : rate
      const manager = scope === 'user' ? member : admin
      const profile = await api(manager, 'POST', `${base}/agents`, draft(`${scope}-writer`, [selected]))
      const source = `${base}/agents/${profile.id}`
      assert.equal((await choices(member))[0].id, profile.id)
      if (scope === 'user') {
        assert.deepEqual(await choices(admin), [])
        assert.equal((await admin.request.post(chats, { data: { agent_id: profile.id } })).status(), 404)
      } else {
        assert.equal((await member.request.patch(source, { data: { enabled: false } })).status(), 403)
      }
      await recordedModel(admin, async (model, ask) => {
        const { id } = await api(member, 'POST', chats, { agent_id: profile.id, model })
        const path = `${chats}/${id}`
        const { user: guest } = await api(admin, 'GET', '/api/me')
        assert.notEqual(user.id, guest.id)
        const share = `${path}/members/${guest.id}`
        const checkPrompt = (input, guided) => {
          assert.equal(input.includes(profile.instructions), guided)
          assert.equal(input.includes(profile.title), guided)
          for (const skill of [rate, terms]) assert.equal(input.includes(skill.name), guided && skill === selected)
          assert.ok(!input.includes('sales-tone'))
        }
        checkPrompt(await ask(member, id, 'Initial question'), true)
        await api(manager, 'PATCH', source, { instructions: 'Revised instructions.', title: 'Revised' })
        const fresh = await api(member, 'POST', chats, { agent_id: profile.id })
        assert.equal((await api(member, 'GET', `${chats}/${fresh.id}`)).agent.instructions, 'Revised instructions.')
        await api(manager, 'PATCH', source, { enabled: false })
        assert.deepEqual(await choices(member), [])
        assert.equal((await member.request.post(chats, { data: { agent_id: profile.id } })).status(), 404)
        await api(manager, 'PATCH', source, { enabled: true })
        assert.equal((await choices(member))[0].title, 'Revised')
        await api(member, 'PUT', share, { role: 'viewer' })
        await checkGuest(admin, id, 'viewer', profile)
        assert.equal((await admin.request.post(`${path}/messages`, { data: { content: 'Read only' } })).status(), 403)
        checkPrompt(await ask(member, id, 'With a reader'), false)
        await api(member, 'PUT', share, { role: 'participant' })
        checkPrompt(await ask(admin, id, 'As a participant'), false)
        checkPrompt(await ask(member, id, 'With a participant'), false)
        const copy = await checkGuest(admin, id, 'participant', profile)
        assert.equal((await api(member, 'GET', path)).agent.instructions, profile.instructions)
        await api(manager, 'DELETE', source)
        assert.deepEqual(await choices(member), [])
        assert.equal((await member.request.post(chats, { data: { agent_id: profile.id } })).status(), 404)
        await api(member, 'DELETE', share)
        await checkPicker(member, id, [])
        assert.equal((await admin.request.get(path)).status(), 404)
        const { agent } = await api(member, 'GET', path)
        assert.equal(agent.id, undefined)
        assert.equal(agent.instructions, profile.instructions)
        assert.deepEqual(agent.skill_ids, [selected.id])
        checkPrompt(await ask(member, id, 'Alone again'), true)
        await checkPicker(member, id, [selected])
        const page = await member.newPage()
        await page.goto(`/w/1/conversations/${id}`)
        await button(page, `Saved agent details for ${profile.title}`).click()
        await page.getByRole('dialog').getByText(profile.instructions).waitFor()
        await page.close()
        await checkSkills(admin, copy.id, [rate, terms])
      })
    },
    scripted,
  )
}

scenario(
  'a name conflict keeps the draft, and blank and edited copies keep separate guidance',
  async (s) => {
    await setUp(s)
    const { context, page } = s
    await page.goto(settings)
    const dialog = page.getByRole('dialog')
    const instructions = field(dialog, 'Instructions')
    const start = async (name) => {
      await button(page, 'New agent').click()
      await button(dialog, name).click()
    }
    const save = async () => {
      await button(dialog, 'Save agent').click()
      await dialog.waitFor({ state: 'hidden' })
    }
    await start('Sales assistant')
    const original = await instructions.inputValue()
    await save()
    const [first] = await choices(context)
    const chat = await api(context, 'POST', chats, { agent_id: first.id })
    await start('Sales assistant')
    await instructions.fill('Write in short paragraphs.')
    await button(dialog, 'Save agent').click()
    await dialog.getByRole('alert').waitFor()
    assert.equal(await instructions.inputValue(), 'Write in short paragraphs.')
    await field(dialog, 'Short name').fill('sales-copy')
    await field(dialog, 'Title').fill('Short quotes')
    await save()
    await button(page, 'Edit Sales assistant').click()
    await instructions.fill('Ask about delivery.')
    await save()
    await start('Sales assistant')
    assert.equal(await instructions.inputValue(), original)
    await button(dialog, 'Cancel').click()
    await start('Start blank')
    assert.equal(await instructions.inputValue(), '')
    await field(dialog, 'Title').fill('Review')
    await field(dialog, 'Short name').fill('review')
    await field(dialog, 'Description').fill('Check a proposal.')
    await instructions.fill('Flag any missing dates.')
    await save()
    const { agents } = await api(context, 'GET', `${personal}/agents`)
    assert.deepEqual(
      agents.map(({ name, instructions }) => [name, instructions]),
      [
        ['review', 'Flag any missing dates.'],
        ['sales-assistant', 'Ask about delivery.'],
        ['sales-copy', 'Write in short paragraphs.'],
      ],
    )
    assert.equal((await api(context, 'GET', `${chats}/${chat.id}`)).agent.instructions, original)
    await checkArchive(context, `${workspace}/export`, { 'agents.json': agents }, [
      'customer-support',
      'hr-assistant',
      'project-manager',
      'personal-assistant',
    ])
    await button(page, 'New chat Review').click()
    await button(page, 'Choose an agent, currently Review').waitFor()
    await page.getByRole('combobox', { name: 'Message' }).fill('system')
    await button(page, 'Send').click()
    await page
      .getByText(/system:.*Flag any missing dates\./s)
      .first()
      .waitFor({ timeout: 45000 })
  },
  scripted,
)

scenario(
  'the two personal archives and the workspace archive separate saved profiles from shared chat copies',
  async (s) => {
    const { admin, member, team, user, rate, terms } = await fixtures(s)
    const mine = await api(admin, 'POST', `${personal}/agents`, draft('private-admin', [terms, rate]))
    const theirs = await api(member, 'POST', `${personal}/agents`, draft('private-member'))
    const teamAgent = await api(admin, 'POST', `${team}/agents`, draft('team-quotes', [rate]))
    const company = await api(admin, 'POST', `${workspace}/agents`, draft('company-quotes', [terms]))
    const { id } = await api(admin, 'POST', chats, { agent_id: mine.id })
    await turn(admin, id, 'Share this proposal')
    await api(admin, 'PUT', `${chats}/${id}/members/${user.id}`, { role: 'viewer' })
    await api(member, 'POST', `${chats}/${id}/copy`, {})
    const edited = await api(admin, 'PATCH', `${personal}/agents/${mine.id}`, {
      instructions: 'Edited private guidance.',
      enabled: false,
    })
    const path = `${workspace}/export`
    const archive = await checkArchive(admin, path, { 'agents.json': [edited] }, [
      theirs.instructions,
      teamAgent.instructions,
      company.instructions,
    ])
    const entries = archive.file(/^conversations\/.*\.json$/)
    assert.equal(entries.length, 1)
    const { conversation } = JSON.parse(await entries[0].async('string'))
    assert.equal(conversation.id, id)
    assert.equal(conversation.agent.instructions, mine.instructions)
    assert.equal(conversation.agent.skills_mode, 'selected')
    assert.deepEqual(conversation.agent.skill_ids, [terms.id, rate.id])
    await checkArchive(member, path, { 'agents.json': [theirs] }, [mine.instructions, edited.instructions, mine.name])
    assert.equal((await member.request.post(`${path}/workspace`, { data: {} })).status(), 403)
    await checkArchive(
      admin,
      `${path}/workspace`,
      {
        'agents.json': [company],
        [`spaces/${teamAgent.space_id}-Sales/agents.json`]: [teamAgent],
      },
      [mine.instructions, edited.instructions, theirs.instructions, 'Share this proposal'],
    )
  },
  scripted,
)

scenario(
  'the first message offers only skills selected by the draft agent',
  async (s) => {
    const { member, rate } = await fixtures(s)
    const profile = await api(member, 'POST', `${personal}/agents`, draft('draft-sales', [rate]))
    const page = await member.newPage()
    await page.goto('/w/1/conversations')
    await button(page, 'Choose an agent, currently Standard assistant').click()
    await button(page, profile.title).click()
    const composer = page.getByRole('combobox', { name: 'Message' })
    await composer.fill('/')
    const options = page.getByRole('listbox', { name: 'Skills' }).getByRole('option')
    await options.first().waitFor()
    assert.equal(await options.count(), 1)
    assert.match(await options.first().textContent(), /\/sales-rate/)
    await options.first().click()
    await page.waitForFunction(
      (box) => box.value.trim() === 'Use the sales-rate skill.',
      await composer.elementHandle(),
    )
    await page.close()
  },
  scripted,
)

scenario(
  'all and selected skills follow the current skill contents and team access',
  async (s) => {
    const { admin, member, team, user, tone, rate, terms } = await fixtures(s)
    const all = await api(member, 'POST', `${personal}/agents`, draft('all-skills'))
    const selected = await api(member, 'POST', `${personal}/agents`, draft('selected-skills', [rate, tone]))
    const first = await api(member, 'POST', chats, { agent_id: all.id })
    const second = await api(member, 'POST', chats, { agent_id: selected.id })
    await checkSkills(member, first.id, [tone, rate, terms], all)
    await checkSkills(member, second.id, [tone, rate], selected)
    assert.match(await turn(member, second.id, 'tool:read_skill {"name":"sales-terms"}'), /skill not found/)
    await api(admin, 'PATCH', `${team}/skills/${rate.id}`, { body: 'Ask for the revised rate.' })
    assert.match(await turn(member, second.id, readRate), /Ask for the revised rate/)
    await api(admin, 'DELETE', `${team}/members/${user.id}`)
    await checkSkills(member, second.id, [tone], selected)
    assert.match(await turn(member, second.id, readRate), /skill not found/)
  },
  scripted,
)

scenario(
  'an empty selection allows only an approved folder pin and loses it on revocation',
  async (s) => {
    const { admin, team, user } = await fixtures(s)
    const profile = await api(admin, 'POST', `${team}/agents`, draft('no-skills', []))
    const { id } = await api(admin, 'POST', chats, { agent_id: profile.id })
    await checkSkills(admin, id, [], profile)
    const pin = await bindFolder(admin, team, id)
    await checkSkills(admin, id, [pin], profile)
    assert.match(await turn(admin, id, readRate), /Use the rate for this folder/)
    await api(admin, 'POST', `${team}/folder-skills`, { path: pin.origin, digest: pin.digest, enabled: false })
    await checkSkills(admin, id, [], profile)
    assert.match(await turn(admin, id, readRate), /skill not found/)
    const refused = await admin.request.put(`${chats}/${id}/members/${user.id}`, { data: { role: 'viewer' } })
    assert.equal(refused.status(), 409)
    assert.equal((await refused.json()).code, 'conversation_private_attachments')
  },
  scripted,
)
