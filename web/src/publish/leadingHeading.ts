import { parseBlocks } from '../markdown'

export interface LeadingHeading {
  title: string
  level: number
  rest: string
}

export function splitLeadingHeading(text: string): LeadingHeading | null {
  const first = parseBlocks(text)[0]
  if (!first || first.kind !== 'heading' || first.text.trim() === '') return null
  const lines = text.replace(/\r\n?/g, '\n').split('\n')
  let end = 1
  while (end <= lines.length && parseBlocks(lines.slice(0, end).join('\n'))[0]?.kind !== 'heading') end++
  const kept = lines.slice(0, end).filter((line) => parseBlocks(line).length === 0)
  return { title: first.text, level: first.level, rest: [...kept, ...lines.slice(end)].join('\n') }
}
