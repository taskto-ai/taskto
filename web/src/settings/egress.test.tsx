// @vitest-environment jsdom

import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { setPreferences } from '../i18n'
import { EgressContext, EgressMessage } from './parts'

afterEach(async () => {
  cleanup()
  await setPreferences({ user: 'en' })
})

test.each([
  ['en', false, 'Ask the server operator'],
  ['en', true, 'Server admin → Network access'],
  ['pt-BR', false, 'Peça à pessoa responsável pelo servidor'],
  ['pt-BR', true, 'Admin do servidor → Acesso à rede'],
])('%s refusal for operator=%s', async (locale, operator, next) => {
  await setPreferences({ user: locale })
  const { container } = render(
    <EgressContext.Provider value={{ networkWorkspace: operator ? 1 : null }}>
      <EgressMessage code="egress_refused" fallback="private.example" />
    </EgressContext.Provider>,
  )
  expect(container.textContent).toContain(next)
  expect(container.textContent).not.toContain('private.example')
  if (operator) expect(screen.getByRole('link').getAttribute('href')).toContain('/server/network')
  else expect(within(container).queryByRole('link')).toBeNull()
})
