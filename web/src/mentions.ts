import type { MentionNames } from './markdown'

export type MentionPerson = { id: number; name: string }

export const mentionOf = (p: MentionPerson) =>
  `@[${p.name.replace(/[[\]()\\\r\n]+/g, ' ').trim() || p.id}](user:${p.id})`

export const mentionNames = (people: MentionPerson[], unknown: string): MentionNames => ({
  names: new Map(people.map((p) => [String(p.id), p.name])),
  unknown,
})
