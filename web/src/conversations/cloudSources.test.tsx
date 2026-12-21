// @vitest-environment jsdom

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { CloudSourcesDialog } from './CloudSources'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const url = '/api/workspaces/1/conversations/10'

test('the owner sees each cloud file the conversation read by its reference, source and times', async () => {
  fakeFetch({
    [`GET ${url}/file-reads`]: {
      body: {
        reads: [
          {
            ref: 'drive:7:abc',
            source: 'Team Drive',
            modified_at: '2026-03-04T05:06:07.000Z',
            retrieved_at: '2026-03-05T06:07:08.000Z',
          },
          { ref: 'drive:7:old', source: 'Team Drive', modified_at: null, retrieved_at: '2026-03-05T06:07:08.000Z' },
        ],
      },
    },
  })
  render(<CloudSourcesDialog url={url} open onClose={() => {}} />)
  expect(await screen.findByText('drive:7:abc')).toBeTruthy()
  expect(screen.getByText('drive:7:old')).toBeTruthy()
  expect(screen.getAllByText('Team Drive')).toHaveLength(2)
  expect(screen.getByText('Modified time not reported')).toBeTruthy()
  expect(screen.getAllByText(/^Read /)).toHaveLength(2)
})

test('a conversation that read no cloud file says so', async () => {
  fakeFetch({ [`GET ${url}/file-reads`]: { body: { reads: [] } } })
  render(<CloudSourcesDialog url={url} open onClose={() => {}} />)
  expect(await screen.findByText("The agent hasn't read a cloud file in this conversation.")).toBeTruthy()
})
