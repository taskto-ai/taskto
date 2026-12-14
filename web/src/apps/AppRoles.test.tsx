// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { AppRoles } from './AppRoles'

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await setPreferences({ user: null })
})

test.each([
  ['en', 'Review changes', 'See the app: allowed → not allowed'],
  ['pt-BR', 'Revisar alterações', 'Ver o aplicativo: permitido → não permitido'],
])('shows a role removal in %s', async (locale, review, impact) => {
  await setPreferences({ user: locale })
  const access = {
    roles: ['user'],
    restricted: true,
    view: true,
    design: false,
    publish: false,
    submit: true,
    manage_roles: false,
    read_records: 'own',
    modify_records: 'own',
  }
  fakeFetch({
    'GET /app/roles': { body: { grants: [{ user_id: 5, roles: ['user'] }] } },
    'GET /space/members': { body: { members: [{ id: 5, name: 'Alex', role: 'editor' }] } },
    'POST /app/roles/preview': {
      body: {
        confirmation: 'fixture',
        changes: [
          {
            id: 5,
            name: 'Alex',
            before: access,
            after: { ...access, view: false, submit: false, read_records: 'none', modify_records: 'none' },
          },
        ],
      },
    },
  })
  render(<AppRoles base="/app" spaceBase="/space" />)
  const checkbox = await screen.findByRole('checkbox', { name: /User: Alex|Usuário: Alex/ })
  fireEvent.click(checkbox)
  fireEvent.click(screen.getByRole('button', { name: review }))
  expect(await screen.findByText(impact)).toBeTruthy()
  expect(screen.getByText('Alex')).toBeTruthy()
})

test('the roles say what they narrow and how to give the app back to the whole space', async () => {
  fakeFetch({
    'GET /app/roles': { body: { grants: [] } },
    'GET /space/members': { body: { members: [{ id: 5, name: 'Alex', role: 'editor' }] } },
  })
  render(<AppRoles base="/app" spaceBase="/space" />)
  expect(await screen.findByText(/Roles only narrow what a member’s role in the space allows/)).toBeTruthy()
  expect(screen.getByText('Clear every role to give the app back to the whole space.')).toBeTruthy()
})
