// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { DocumentImpact } from './DocumentImpact'

const base = '/api/workspaces/1/spaces/3'
const publication = { kind: 'document', subject: 'plan.md', title: 'Customer plan', created_by: 7 }

afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
})

test('the publisher sees their link and a visible pin', async () => {
  beginSession(7)
  fakeFetch({
    [`GET ${base}/publications`]: { body: { publications: [publication] } },
    [`GET ${base}/document-pins`]: { body: { docs: [{ path: 'plan.md' }] } },
  })
  render(<DocumentImpact base={base} path="plan.md" />)
  expect(await screen.findByText(/Customer plan.*stop working permanently/)).toBeTruthy()
  expect(await screen.findByText(/pin for “plan.md” will be removed/)).toBeTruthy()
  expect(screen.getByText(/Links and cards pointing/)).toBeTruthy()
})

test('another writer sees only general guidance when no pin is visible', async () => {
  beginSession(8)
  fakeFetch({
    [`GET ${base}/publications`]: { body: { publications: [publication] } },
    [`GET ${base}/document-pins`]: { body: { docs: [] } },
  })
  render(<DocumentImpact base={base} path="plan.md" />)
  expect(await screen.findByText(/Links and cards pointing/)).toBeTruthy()
  await vi.waitFor(() => expect(screen.queryByText(/Customer plan/)).toBeNull())
  expect(screen.queryByText(/pin for/)).toBeNull()
})
