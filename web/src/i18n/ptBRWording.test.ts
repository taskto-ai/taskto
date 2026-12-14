import { expect, test } from 'vitest'
import ptBR from './locales/pt-BR'

const allowed = new Set([
  'palette.keywords.goApps',
  'palette.keywords.buildApp',
  'palette.keywords.notifications',
  'settings.server.providers.scopesHint',
])

function strings(value: unknown, path: string, out: Map<string, string>) {
  if (typeof value === 'string') {
    out.set(path, value)
  } else if (value && typeof value === 'object') {
    for (const [key, child] of Object.entries(value)) {
      strings(child, path ? `${path}.${key}` : key, out)
    }
  }
  return out
}

function plain(text: string) {
  return text
    .replace(/\{[^}]*\}/g, '')
    .split(/[<>]/)
    .filter((_, index) => index % 2 === 0)
    .join(' ')
    .replace(/\(docs\/[^)]*\)/g, '')
    .replace(/\S*@\S*/g, '')
    .replace(/https?:\/\/\S+/g, '')
    .replace(/Google Workspace/g, '')
}

function found(pattern: RegExp) {
  const hits: string[] = []
  for (const [path, text] of strings(ptBR, '', new Map())) {
    if (!allowed.has(path) && pattern.test(plain(text))) hits.push(path)
  }
  return hits
}

const variants: [string, RegExp][] = [
  ['workspace', /workspace/i],
  ['aplicativo', /aplicativ|aplicaç/i],
  ['email without a hyphen', /(?<![-\w])emails?\b/i],
  ['papel for role', /\bpap(?:el|éis)\b/i],
  ['visualizador for reader', /visualizador/i],
  ['construtor for builder', /construtor/i],
  ['pesquisar for search', /pesquis/i],
  ['pré-visualizar for preview', /pré-?visualiz|visualizar/i],
]

for (const [name, pattern] of variants) {
  test(`pt-BR never says ${name}`, () => {
    expect(found(pattern)).toEqual([])
  })
}

test('pt-BR names the chosen words once', () => {
  const pt = ptBR as unknown as {
    settings: { members: Record<string, string>; spaces: Record<string, string> }
    apps: { roles: Record<string, string>; markdownInput: Record<string, string> }
    shell: Record<string, string>
  }
  expect(pt.settings.members.role).toBe('Função')
  expect(pt.settings.spaces.viewerBody).toContain('Um leitor')
  expect(pt.apps.roles.builder).toBe('Criador')
  expect(pt.apps.roles.open).toBe('Funções')
  expect(pt.apps.markdownInput.preview).toBe('Prévia')
  expect(pt.shell.newWorkspaceHelp).toContain('espaço de trabalho')
})
