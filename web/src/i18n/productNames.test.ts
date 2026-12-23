import { describe, expect, test } from 'vitest'
import en from './locales/en'
import ptBR from './locales/pt-BR'

const locales: Record<string, unknown> = { en, 'pt-BR': ptBR }

const lookup = (locale: unknown, key: string): unknown => {
  let value = locale
  for (const part of key.split('.')) value = (value as Record<string, unknown> | undefined)?.[part]
  return value
}

const walk = (root: unknown, visit: (value: string, path: string) => void) => {
  const go = (value: unknown, path: string) => {
    if (typeof value === 'string') visit(value, path)
    else if (value && typeof value === 'object') {
      for (const [key, child] of Object.entries(value)) go(child, path ? `${path}.${key}` : key)
    }
  }
  go(root, '')
}

const operatorTerms = /\bCLI (?:workers?|proxy|working folders?|conversation folders?|folders?|tools|worker volume)\b/gi
const ptOperatorTerms =
  /\b(?:CLI workers?|workers? (?:de|das) CLIs?|workers? de CLI|proxy de CLI|CLI proxy|workers das CLIs)\b/gi

const cliKeywords = new Set(['palette.keywords.cliAccounts', 'palette.keywords.settingsCliAccounts'])

describe.each(Object.entries(locales))('%s', (_name, locale) => {
  test('the coding agent is not called a CLI outside the operator’s terms', () => {
    const found: string[] = []
    walk(locale, (value, path) => {
      if (cliKeywords.has(path) || path.startsWith('settings.server.')) return
      const rest = value
        .replace(/\{[^}]*\}|docs\/[\w.-]+/g, '')
        .replace(operatorTerms, '')
        .replace(ptOperatorTerms, '')
      if (/\bCLIs?\b|command[- ]line|linha de comando|agentes? de código|code agent/i.test(rest)) found.push(path)
    })
    expect(found).toEqual([])
  })

  test('the product is written taskto.ai, or taskto where a program is named', () => {
    const programNamed = new Set([
      'errors.node_protocol',
      'desk.computerTerminal.command.program',
      'settings.computers.installGuide',
      'settings.computers.behindUser',
      'settings.computers.behindProtected',
      'settings.computers.installerCommands',
      'settings.about.cliWorker.otherInstallation',
      'settings.events.links.checkPaymentLink',
    ])
    const found: string[] = []
    walk(locale, (value, path) => {
      if (programNamed.has(path)) return
      if (/Taskto|TaskTo/.test(value) || /(?<![\w./-])taskto(?![\w.])/.test(value)) found.push(path)
    })
    expect(found).toEqual([])
  })
})

test('the program’s name stays lowercase where a person types it', () => {
  expect(en.errors.node_protocol).toContain('taskto')
  expect(lookup(ptBR, 'errors.node_protocol')).toContain('taskto')
})

test('the Server admin names stay CLI worker and CLI proxy', () => {
  expect(en.settings.server.names.cli_workers).toBe('CLI workers')
  expect(en.settings.server.names.cli_proxy_url).toBe('CLI proxy URL')
  expect(en.settings.about.cliWorker.title).toBe('CLI worker')
})

test('the coding agent audit labels say coding agent in one form', () => {
  expect(en.settings.audit.actions.cli_account_connected).toBe('Coding agent account connected')
  expect(en.settings.audit.actions.shared_cli_account_created).toBe('Shared coding agent account added')
  for (const key of [
    'cli_account_connected',
    'cli_account_disconnected',
    'cli_account_location_changed',
    'cli_account_modes_changed',
    'shared_cli_account_created',
    'shared_cli_account_updated',
    'shared_cli_account_removed',
  ]) {
    expect(lookup(ptBR, `settings.audit.actions.${key}`), key).toContain('agente de programação')
  }
})

test('Microsoft’s root folder takes its own name, not the uploads page’s', () => {
  expect(lookup(en, 'files.microsoft.myFiles')).toBe('OneDrive')
  expect(lookup(ptBR, 'files.microsoft.myFiles')).toBe('OneDrive')
})
