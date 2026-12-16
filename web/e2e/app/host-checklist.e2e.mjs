import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

scenario('an operator can resume host setup and undo a step', async (s) => {
  const { page } = s
  await setUp(s)
  await page.goto('/w/1/server/status')
  const details = page.getByText('Host setup', { exact: true })
  const step = page.getByRole('checkbox', { name: /second SSH session/ })
  await details.click()
  await step.click()
  await page.getByText('1 of 5 complete').waitFor()
  await page.reload()
  await page.getByText('1 of 5 complete').waitFor()
  await details.click()
  assert.ok(await step.isChecked())
  await step.click()
  await page.getByText('0 of 5 complete').waitFor()
})
