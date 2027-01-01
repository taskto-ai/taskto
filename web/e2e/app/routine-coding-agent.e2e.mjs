import assert from 'node:assert/strict'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'playwright/test'
import { fakeWorker, poll } from '../fakeworker.mjs'
import { api, focusOn, scenario, setUp, smallTargets } from '../support.mjs'

const workspace = '/api/workspaces/1'

function wordsOf(language) {
  const read = (name) =>
    JSON.parse(readFileSync(new URL(`../../src/i18n/locales/${language}/${name}.json`, import.meta.url), 'utf8'))
  return {
    routines: read('routines').routines,
    question: read('conversations/question').conversations.question,
    errors: read('errors').errors,
    footer: read('conversations/footer').conversations.footer,
  }
}

async function noSideScroll(page, what) {
  const [scroll, client] = await page.evaluate(() => [
    document.documentElement.scrollWidth,
    document.documentElement.clientWidth,
  ])
  assert.ok(scroll <= client, `${what}: the page scrolls sideways (${scroll} > ${client})`)
}

async function fitsAPhone(page, what) {
  const size = page.viewportSize()
  await page.setViewportSize({ width: 390, height: 844 })
  await noSideScroll(page, `${what} on a phone`)
  await page.setViewportSize(size)
  await noSideScroll(page, what)
}

const proposal = (title, runs_on) =>
  `tool:propose_routine ${JSON.stringify({
    title,
    prompt: 'Read the release notes and write what is missing.',
    calendar: { days: ['mon', 'fri'], at: '08:00', time_zone: 'UTC' },
    notify: 'always',
    runs_on,
  })}`

function wholeRoutine(language, phone) {
  const worker = fakeWorker()
  const words = wordsOf(language)
  const { coding, runs, proposal: card } = words.routines
  const press = (locator) => (phone ? locator.tap() : locator.click())
  scenario(
    `routine on a coding agent, ${language}${phone ? ' on a phone' : ''}: proposed, reviewed, accepted, asked, answered and done`,
    async (s) => {
      const { page, context } = s
      test.setTimeout(240_000)
      try {
        await setUp(s)
        await api(context, 'PATCH', '/api/me', { locale: language })
        await worker.signInToClaude(context)
        const mark = join(s.server.dir, 'ran')
        worker.script({ tool: { name: 'Bash', input: { command: 'make notes' }, appends_to: mark } })
        const routines = async () => (await api(context, 'GET', `${workspace}/routines`)).routines

        const chat = await api(context, 'POST', `${workspace}/conversations`, {})
        await page.goto(`/w/1/conversations/${chat.id}`)
        const say = async (text) => {
          await page.locator('textarea').first().fill(text)
          await page
            .locator('textarea')
            .first()
            .press(phone ? 'Control+Enter' : 'Enter')
        }

        await say(proposal('Unavailable', 'codex'))
        const refusal = words.errors.routine_coding_unavailable
          .replace('{cli}', 'Codex')
          .replace('{reason}', words.errors.routine_coding_unavailable_reason.not_connected)
        await page.getByText(refusal).waitFor()
        assert.deepEqual(await routines(), [], 'an unavailable coding agent saved a routine')

        await say(proposal('Release notes', 'claude'))
        const review = page.getByRole('link', { name: new RegExp(coding.review) })
        await review.waitFor()
        await page.getByText(card.review).waitFor()
        assert.equal(await page.getByRole('button', { name: new RegExp(card.turnOn) }).count(), 0)
        const [proposed] = await routines()
        assert.deepEqual(proposed.model, { provider: 'cli-claude', model_id: 'default' })
        assert.ok(proposed.paused_at && !proposed.accepted_at)

        await page.getByRole('button', { name: words.footer.answerAgain }).waitFor()
        await press(review)
        const screen = page.getByRole('region', { name: coding.review })
        await screen.waitFor()
        for (const said of [
          'Read the release notes and write what is missing.',
          coding.may,
          coding.readsClaude,
          coding.asks,
          coding.never,
        ])
          await screen.getByText(said).waitFor()
        await fitsAPhone(page, 'the review')
        if (phone) assert.deepEqual(await smallTargets(page, '.ui-routine-review :is(button, select)'), [])
        const accept = screen.getByRole('button', { name: words.routines.codingAccept })
        const account = screen.getByRole('combobox', { name: coding.account, exact: true })
        assert.match(await account.inputValue(), /^claude\.\d+$/, 'the only account is chosen')
        await accept.focus()
        await page.keyboard.press('Enter')
        await focusOn(page.getByRole('button', { name: words.routines.resume, exact: true }))
        const [accepted] = await routines()
        assert.ok(accepted.accepted_at && accepted.paused_at, 'accepting does not turn it on')
        assert.match(accepted.model.account, /^claude\./)

        await press(page.getByRole('button', { name: words.routines.runNow }))
        await page.getByText(runs.askTitle).waitFor({ timeout: 60_000 })
        assert.equal(existsSync(mark), false, 'it acted before the answer')
        await fitsAPhone(page, 'the routine that asks')

        await page.goto('/w/1/conversations/routines')
        await page.getByText(runs.needsYou, { exact: true }).waitFor()
        await fitsAPhone(page, 'the list')
        await press(page.getByRole('link', { name: new RegExp(runs.answer) }))
        const allow = page.getByRole('button', { name: words.question.allow })
        await allow.waitFor()
        await press(allow)
        await poll('the run is done', async () => (await routines())[0].last_run?.state === 'done')
        assert.equal(readFileSync(mark, 'utf8'), 'ran\n')

        await page.goto('/w/1/conversations/routines')
        await page.getByText(runs.state.done, { exact: true }).waitFor()
        assert.equal(await page.getByText(runs.needsYou, { exact: true }).count(), 0)
      } finally {
        await worker.stop()
      }
    },
    {
      serverArgs: (dir) => worker.serverArgs(dir),
      ...(phone ? { viewport: { width: 390, height: 844 }, touch: true } : {}),
    },
  )
}

wholeRoutine('en', false)
wholeRoutine('pt-BR', true)
