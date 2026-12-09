import { afterEach, expect, test } from 'vitest'
import { setPreferences, t } from '../i18n'
import { actionMatches, paletteActions } from './actions'

afterEach(async () => {
  await setPreferences({ user: null })
})

const home = { id: 1, name: 'Home' }
const team = { id: 4, name: 'Team' }

test('matching ignores case and accents', async () => {
  await setPreferences({ user: 'pt-BR' })
  const actions = paletteActions('member', [home, team], home.id, 'conversations')
  const found = actions.filter((action) => actionMatches(action, 'configuracoes', t))
  expect(found.map((action) => action.id)).toContain('goSettings')
  expect(actions.filter((action) => actionMatches(action, 'CONFIGURACOES', t)).map((action) => action.id)).toContain(
    'goSettings',
  )
})

test('admin-only actions are hidden from a member', () => {
  const member = paletteActions('member', [home, team], home.id, 'home').map((action) => action.id)
  const admin = paletteActions('admin', [home], home.id, 'home').map((action) => action.id)
  expect(member).not.toContain('settingsMembers')
  expect(member).not.toContain('settingsSpaces')
  expect(admin).toContain('settingsMembers')
  expect(admin).toContain('settingsSpaces')
  expect(member).toContain('settingsTokens')
  expect(member).toContain('settingsSessions')
  expect(member.filter((id) => id.startsWith('switchWorkspace'))).toEqual(['switchWorkspace-4'])
  expect(admin.some((id) => id.startsWith('switchWorkspace'))).toBe(false)
})

test('settings actions match old and new names in both languages', async () => {
  for (const [language, queries] of [
    [
      'en',
      [
        ['settingsProviders', 'provider', 'AI services'],
        ['settingsCliAccounts', 'CLI', 'Coding agents'],
        ['settingsConnections', 'connections', 'Cloud files'],
      ],
    ],
    [
      'pt-BR',
      [
        ['settingsProviders', 'provedor', 'serviços de IA'],
        ['settingsCliAccounts', 'CLI', 'agentes de programação'],
        ['settingsConnections', 'conexões', 'arquivos na nuvem'],
      ],
    ],
  ] as const) {
    await setPreferences({ user: language })
    const actions = paletteActions('member', [home], home.id, 'home')
    for (const [id, oldName, newName] of queries) {
      const action = actions.find((item) => item.id === id)
      if (!action) throw new Error(`Missing action ${id}`)
      expect(actionMatches(action, oldName, t)).toBe(true)
      expect(actionMatches(action, newName, t)).toBe(true)
    }
  }
})
