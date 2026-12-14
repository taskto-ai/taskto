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
  const at = lines.findIndex((line) => parseBlocks(line)[0]?.kind === 'heading')
  if (at < 0) return null
  return { title: first.text, level: first.level, rest: lines.filter((_, i) => i !== at).join('\n') }
}
