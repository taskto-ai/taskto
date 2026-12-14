// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, Workspace } from '../api'
import { fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const me = (over: Partial<Me> = {}): Me => ({
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  is_operator: false,
  has_password: true,
  password_login: true,
  ...over,
})
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }
const other: Workspace = { id: 2, name: 'Other', role: 'admin' }

const refused = { status: 400, body: { error: 'x', code: 'egress_refused', params: { host: 'private.example' } } }

const speech = {
  engine: 'api',
  settings: {
    engine: 'api',
    api: { base_url: 'https://example.com/v1', model: 'tts', voice: 'alloy', api_key: 'not set' },
  },
}
const dictation = {
  engine: 'api',
  settings: {
    engine: 'api',
    language: '',
    api: { base_url: 'https://example.com/v1', model: 'whisper-1', api_key: 'not set' },
    accepted_notice: '',
  },
  local: { model: 'parakeet-v3', state: 'ready', progress: 1 },
  addons: [],
  credits: [],
  max_seconds: 600,
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const forms = [
  {
    name: 'voice',
    tab: 'voice',
    route: '/api/workspaces/1/speech',
    status: speech,
    edit: async () => fireEvent.change(await screen.findByLabelText('Voice'), { target: { value: 'nova' } }),
  },
  {
    name: 'dictation',
    tab: 'dictation',
    route: '/api/workspaces/1/dictation',
    status: dictation,
    edit: async () => fireEvent.change(await screen.findByLabelText('Model'), { target: { value: 'other' } }),
  },
]

for (const form of forms) {
  test.each([false, true])(
    `a blocked ${form.name} address gives the right next step for operator=%s`,
    async (operator) => {
      fakeFetch({
        [`GET ${form.route}`]: { body: form.status },
        [`PATCH ${form.route}`]: refused,
      })
      render(<SettingsPage me={me({ is_operator: operator })} workspace={admin} area="admin" tab={form.tab} />)
      await form.edit()
      fireEvent.click(screen.getByRole('button', { name: 'Save' }))
      const message = await screen.findByText(/The server refused to connect/)
      expect(message.textContent).not.toContain('private.example')
      if (operator) {
        expect(
          within(message)
            .getByRole('link', { name: /Server admin → Network/ })
            .getAttribute('href'),
        ).toContain('/server/network')
      } else {
        expect(message.textContent).toContain('Ask the server operator')
        expect(within(message).queryByRole('link')).toBeNull()
      }
    },
  )
}

const showRefusal = async (user: Me, workspace: Workspace) => {
  fakeFetch({
    [`GET /api/workspaces/${workspace.id}/providers`]: { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers/listed-models': refused,
  })
  render(<SettingsPage me={user} workspace={workspace} tab="providers" />)
  const own = await screen.findByRole('region', { name: 'Your own AI services' })
  fireEvent.click(await within(own).findByRole('button', { name: 'Add an AI service' }))
  const d = within(await screen.findByRole('dialog'))
  fireEvent.change(d.getByLabelText(/^Address of the AI service/), { target: { value: 'https://llm.example.com/v1' } })
  fireEvent.click(d.getByRole('button', { name: 'Find models' }))
  return d.findByText(/The server refused to connect/)
}

test('an operator who is an admin here is linked to this workspace’s network settings', async () => {
  const message = await showRefusal(me({ is_operator: true, workspaces: [admin] }), admin)
  expect(within(message).getByRole('link').getAttribute('href')).toBe('/w/1/server/network')
})

test('an operator who is only a member here is linked through a workspace where they are admin', async () => {
  const message = await showRefusal(me({ is_operator: true, workspaces: [member, other] }), member)
  expect(within(message).getByRole('link').getAttribute('href')).toBe('/w/2/server/network')
})

test('an operator who is admin nowhere gets the contact text, never a link that redirects away', async () => {
  const message = await showRefusal(me({ is_operator: true, workspaces: [member] }), member)
  expect(within(message).queryByRole('link')).toBeNull()
  expect(message.textContent).toContain('Ask the server operator')
})
