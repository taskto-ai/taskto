import { expect, it } from 'vitest'
import en from './locales/en.json'

it('uses sign in and sign out outside the technical terminology allowlist', () => {
  const allow = new Set([
    'apps.effects.reply.integration_credentials_refused',
    'errors.conversation_shared_cli',
    'errors.app_agent_model_cli',
    'settings.about.updates.reasons.registry',
    'settings.cliAccounts.intro',
    'settings.cliAccounts.ownLogin',
    'settings.cliAccounts.ownSubscription',
    'settings.sharedCli.intro',
    'settings.switching.warning',
    'settings.delete.removedLogins',
    'settings.delete.summary',
    'settings.help.cliAccounts',
    'settings.help.computers',
    'settings.computers.consent',
    'settings.server.passwordSwitch.hostOwned',
    'settings.server.proxies.forwarded.unusable',
    'browser.location.filter',
  ])
  const found: string[] = []
  function visit(value: unknown, path: string) {
    if (typeof value === 'string') {
      if (/\b(?:log in|log out|login|logout)/i.test(value) && !allow.has(path)) found.push(path)
    } else if (value && typeof value === 'object') {
      for (const [key, child] of Object.entries(value)) visit(child, path ? `${path}.${key}` : key)
    }
  }
  visit(en, '')
  expect(found).toEqual([])
})
