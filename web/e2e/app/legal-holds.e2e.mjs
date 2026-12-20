import assert from 'node:assert/strict'
import { api, owner, scenario, setUp } from '../support.mjs'

scenario('legal holds: an admin holds a shared space, the space says so, and releasing it ends the note', async (s) => {
  const { page, context } = s
  await setUp(s)
  const made = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Finance' })

  await page.goto('/w/1/admin/legal-holds')
  await page.getByRole('heading', { name: 'Legal holds', level: 1 }).waitFor()
  await page.getByText('No legal hold in force').waitFor()

  await page.getByRole('button', { name: 'Place a hold' }).click()
  const placing = page.getByRole('dialog', { name: 'Place a legal hold' })
  await placing.getByLabel(/^Shared space/).selectOption({ label: 'Finance' })
  await placing.getByLabel('Label').fill('Case 12')
  await placing.getByLabel('Your password').fill(owner.password)
  await placing.getByRole('button', { name: 'Place hold' }).click()
  await page.getByRole('region', { name: 'Notifications' }).getByText('Legal hold placed').waitFor()

  const inForce = page.getByRole('table', { name: 'Legal holds in force' })
  const row = inForce.getByRole('row').filter({ hasText: 'Finance' })
  assert.equal(await row.count(), 1)
  assert.match(await row.innerText(), /Case 12/)

  const held = await api(context, 'GET', '/api/workspaces/1/legal-holds')
  assert.equal(held.holds.length, 1)
  assert.equal(held.holds[0].space_id, made.id)

  await page.goto('/w/1/admin/spaces')
  await page.getByRole('button', { name: 'Manage Finance' }).click()
  const space = page.getByRole('dialog', { name: 'Finance' })
  await space.getByText('Under legal hold').waitFor()

  await page.goto('/w/1/admin/legal-holds')
  await page.getByRole('button', { name: 'Release the hold on Finance' }).click()
  const releasing = page.getByRole('dialog', { name: 'Release the hold on Finance' })
  await releasing.getByText('Releasing this hold lets no cleanup remove anything right now.').waitFor()
  await releasing.getByLabel('Your password').fill(owner.password)
  await releasing.getByRole('button', { name: 'Release hold' }).click()
  await page.getByRole('region', { name: 'Notifications' }).getByText('Legal hold released').waitFor()

  await page.getByText('No legal hold in force').waitFor()
  const released = page.getByRole('table', { name: 'Released legal holds' })
  assert.equal(await released.getByRole('row').filter({ hasText: 'Finance' }).count(), 1)

  await page.goto('/w/1/admin/spaces')
  await page.getByRole('button', { name: 'Manage Finance' }).click()
  await page.getByRole('dialog', { name: 'Finance' }).getByRole('button', { name: 'Delete space…' }).waitFor()
  assert.equal(await page.getByText('Under legal hold').count(), 0)
})

scenario('legal holds: a range of the audit log is placed with the end after the start', async (s) => {
  const { page } = s
  await setUp(s)
  await page.goto('/w/1/admin/legal-holds')
  await page.getByText('No legal hold in force').waitFor()

  await page.getByRole('button', { name: 'Place a hold' }).click()
  const placing = page.getByRole('dialog', { name: 'Place a legal hold' })
  await placing.getByLabel('What to hold').selectOption('audit_range')
  await placing.getByLabel('From').fill('2026-03-01T08:00')
  await placing.getByLabel('Until').fill('2026-02-01T08:00')
  await placing.getByLabel('Your password').fill(owner.password)
  assert.equal(await placing.getByRole('button', { name: 'Place hold' }).isDisabled(), true)
  await placing.getByLabel('Until').fill('2026-04-01T08:00')
  await placing.getByRole('button', { name: 'Place hold' }).click()
  await page.getByRole('region', { name: 'Notifications' }).getByText('Legal hold placed').waitFor()

  const inForce = page.getByRole('table', { name: 'Legal holds in force' })
  await inForce.getByText(/^Audit log from /).waitFor()
})
