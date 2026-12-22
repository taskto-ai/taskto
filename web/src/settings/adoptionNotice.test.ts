import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'
import en from '../i18n/locales/en/settings/agentActivity.json'
import ptBR from '../i18n/locales/pt-BR/settings/agentActivity.json'

const notice: Record<string, { en: string; ptBR: string }> = {
  people: { en: 'how many people there are', ptBR: 'quantas pessoas há' },
  usedAgent: { en: 'how many used the agent', ptBR: 'quantas usaram o agente' },
  replies: { en: 'how many replies and tokens', ptBR: 'quantas respostas e tokens' },
  tokens: { en: 'tokens that took', ptBR: 'tokens isso gastou' },
  conversations: { en: 'how many conversations,', ptBR: 'quantas conversas,' },
  apps: { en: 'conversations, apps and', ptBR: 'conversas, apps e' },
  cards: { en: 'cards were created', ptBR: 'cartões foram criados' },
  madeBy: { en: 'whether the agent or a person made them', ptBR: 'se o agente ou uma pessoa os criou' },
  origin: { en: 'how each conversation started', ptBR: 'como cada conversa começou' },
}

const figureNotice: Record<string, string> = {
  members: 'people',
  agent_users: 'usedAgent',
  turns: 'replies',
  input_tokens: 'tokens',
  output_tokens: 'tokens',
  conversations: 'conversations',
  apps: 'apps',
  cards: 'cards',
  total: 'conversations',
  by_agent: 'madeBy',
  by_person: 'madeBy',
  manual: 'origin',
  app: 'origin',
  routine: 'origin',
}

function reportFigureNames(): string[] {
  const names = new Set<string>()
  for (const file of ['report.go', 'created.go']) {
    const src = readFileSync(resolve(__dirname, '../../../internal/adoption', file), 'utf8')
    for (const m of src.matchAll(/^\t\w+\s+(?:Figure|Made|\*Started)\s+`json:"([a-z_]+)(?:,omitempty)?"/gm))
      names.add(m[1])
  }
  return [...names]
}

test('every figure of the adoption report has a sentence in the members’ notice', () => {
  const names = reportFigureNames()
  expect(names).toEqual(expect.arrayContaining(['members', 'apps', 'cards', 'conversations', 'by_agent', 'routine']))
  for (const name of names) expect(figureNotice[name], `the figure ${name} has no notice entry`).toBeTruthy()
  for (const topic of Object.values(figureNotice)) expect(notice[topic], `the notice topic ${topic}`).toBeTruthy()
})

test('the notice says each topic in both languages, and keeps the sentence that says what admins never see', () => {
  const added = (body: string, marker: string) => {
    const at = body.indexOf(marker)
    expect(at, `the added sentence starts with ${marker}`).toBeGreaterThan(0)
    return body.slice(at)
  }
  const enAdded = added(en.settings.agentActivity.notice.body, 'Admins also see totals')
  const ptAdded = added(ptBR.settings.agentActivity.notice.body, 'Também vê totais')
  for (const topic of new Set(Object.values(figureNotice))) {
    expect(enAdded, `en: ${topic}`).toContain(notice[topic].en)
    expect(ptAdded, `pt-BR: ${topic}`).toContain(notice[topic].ptBR)
  }
  expect(en.settings.agentActivity.notice.body).toContain('Admins never see your conversations, prompts or replies.')
  expect(en.settings.agentActivity.notice.body).toContain('never for one person')
  for (const word of ['estimate', 'saved', 'minutes']) expect(enAdded, `en: ${word}`).not.toContain(word)
  for (const word of ['estimativa', 'poupou', 'minutos']) expect(ptAdded, `pt-BR: ${word}`).not.toContain(word)
})
