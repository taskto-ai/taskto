import assert from 'node:assert/strict'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'playwright/test'
import { fakeWorker, poll } from '../fakeworker.mjs'
import { api, focusOn, resultsDir, scenario, setUp, smallTargets } from '../support.mjs'

const workspace = '/api/workspaces/1'

function wordsOf(language) {
  const read = (name) =>
    JSON.parse(readFileSync(new URL(`../../src/i18n/locales/${language}/${name}.json`, import.meta.url), 'utf8'))
  return { ...read('routines').routines, question: read('conversations/question').conversations.question }
}

async function fits(page, what) {
  const [scroll, client] = await page.evaluate(() => [
    document.documentElement.scrollWidth,
    document.documentElement.clientWidth,
  ])
  assert.ok(scroll <= client, `${what}: the page scrolls sideways (${scroll} > ${client})`)
  const wide = await page.evaluate(() =>
    [...document.querySelectorAll('.ui-dialog-body')].some((el) => el.scrollWidth > el.clientWidth),
  )
  assert.equal(wide, false, `${what}: the dialog scrolls sideways`)
}

function expiredAndContinued(language, phone) {
  const worker = fakeWorker({ askTimeout: '6s' })
  const words = wordsOf(language)
  const { continueRun: offer, runs } = words
  scenario(
    `routine on a coding agent, ${language}${phone ? ' on a phone' : ''}: nobody answers, and its owner continues the run in the same chat`,
    async (s) => {
      const { page, context } = s
      test.setTimeout(240_000)
      const shot = (name) =>
        process.env.TASKTO_CONTINUE_SHOTS
          ? page.screenshot({ path: join(resultsDir, `continue-${language}-${name}.png`) })
          : undefined
      try {
        await setUp(s)
        await api(context, 'PATCH', '/api/me', { locale: language })
        await worker.signInToClaude(context)
        const mark = join(s.server.dir, 'ran')
        worker.script({ tool: { name: 'Bash', input: { command: 'make deploy' }, appends_to: mark } })
        const { accounts } = await api(context, 'GET', '/api/me/cli-accounts')
        const account = accounts.find((a) => a.cli === 'claude' && a.state === 'connected').selection
        const model = { provider: 'cli-claude', model_id: 'default', account }
        const draft = await api(context, 'POST', `${workspace}/routines`, {
          title: 'Nightly deploy',
          prompt: 'Deploy what is ready.',
          calendar: { days: ['mon'], at: '02:00', time_zone: 'UTC' },
          model,
          notify: 'agent',
        })
        const path = `${workspace}/routines/${draft.id}`
        await api(context, 'POST', `${path}/accept-coding-agent`, { if_version: draft.version, model })
        await api(context, 'POST', `${path}/run`, {})
        const last = async () => (await api(context, 'GET', path)).last_run
        const expired = await poll('the question expires', async () => {
          const run = await last()
          return run.state === 'failed' && run
        })
        assert.equal(expired.error_code, 'routine_approval_expired')
        assert.equal(existsSync(mark), false, 'it acted without an answer')

        await page.goto(`/w/1/conversations/routines%3A${draft.id}`)
        const routine = page.locator('.ui-routine-detail')
        await routine.getByText(runs.approvalExpired, { exact: true }).first().waitFor()
        await fits(page, 'the run history')
        const open = page.getByRole('button', { name: new RegExp(`^${offer.open}`) })
        await open.scrollIntoViewIfNeeded()
        await shot('history')
        if (phone) await open.tap()
        else {
          await open.focus()
          await page.keyboard.press('Enter')
        }
        const dialog = page.getByRole('dialog', { name: offer.open })
        for (const said of [offer.asked, offer.done, offer.newAttempt])
          await dialog.getByText(said, { exact: said === offer.done }).waitFor()
        await dialog.getByText('make deploy').first().waitFor()
        await dialog.getByText(offer.paused).waitFor()
        assert.equal(
          await dialog.getByText(offer.askedMaybe).count(),
          0,
          'an expired question is shown as maybe answered',
        )
        await fits(page, 'the review')
        await shot('review')
        if (phone) assert.deepEqual(await smallTargets(page, '.ui-dialog :is(button, a.ui-button)'), [])
        await page.keyboard.press('Escape')
        await focusOn(open)
        await page.keyboard.press('Enter')
        const go = dialog.getByRole('button', { name: offer.go })
        if (phone) await go.tap()
        else {
          await go.focus()
          await page.keyboard.press('Enter')
        }

        await page.waitForURL(`**/w/1/conversations/${expired.conversation_id}`)
        const allow = page.getByRole('button', { name: words.question.allow })
        await allow.waitFor()
        assert.equal(existsSync(mark), false, 'the old question counted as allowed')
        await shot('asks-again')
        if (phone) await allow.tap()
        else await allow.click()
        await poll('the run is done', async () => (await last()).state === 'done')
        assert.equal(readFileSync(mark, 'utf8'), 'ran\n')

        await page.goto(`/w/1/conversations/routines%3A${draft.id}`)
        await routine.getByText(new RegExp(`.+${runs.approvalExpired}$`)).waitFor()
        assert.equal(await open.count(), 0, 'a finished run is still offered')
        await shot('done')
        const after = await api(context, 'GET', path)
        assert.ok(after.paused_at, 'continuing turned the routine on')
        assert.equal(after.last_run.id, expired.id)
        assert.equal(after.last_run.conversation_id, expired.conversation_id)
      } finally {
        await worker.stop()
      }
    },
    {
      serverArgs: (dir) => worker.serverArgs(dir),
      ...(phone ? { viewport: { width: 390, height: 844 }, touch: true, contextOptions: { colorScheme: 'dark' } } : {}),
    },
  )
}

expiredAndContinued('en', false)
expiredAndContinued('pt-BR', true)
