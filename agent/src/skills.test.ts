import { describe, expect, it } from 'vitest'
import { MAX_SKILLS_BYTES, skillsInstructions, validSkills } from './skills.js'

describe('validSkills', () => {
  it.each(['', '- quote (yours): Quote. When asked for a quote.\n', 'a\tb\n'])('accepts %j', (index) => {
    expect(validSkills(index)).toBe(true)
  })

  it('accepts an index of exactly the limit and refuses one byte more', () => {
    expect(validSkills('a'.repeat(MAX_SKILLS_BYTES))).toBe(true)
    expect(validSkills('a'.repeat(MAX_SKILLS_BYTES + 1))).toBe(false)
  })

  it('counts bytes, not characters', () => {
    expect(validSkills('é'.repeat(MAX_SKILLS_BYTES / 2))).toBe(true)
    expect(validSkills('é'.repeat(MAX_SKILLS_BYTES / 2 + 1))).toBe(false)
  })

  it.each(['a\u0000b', 'a\u001bb', 'a\rb', 'a\u007fb'])('refuses control characters: %j', (index) => {
    expect(validSkills(index)).toBe(false)
  })

  it.each([undefined, null, 5, {}, ['a']])('refuses a value that is not a string: %j', (value) => {
    expect(validSkills(value)).toBe(false)
  })
})

describe('skillsInstructions', () => {
  it('renders nothing for an empty index', () => {
    expect(skillsInstructions('')).toBeUndefined()
  })

  it('tells the agent to read a skill that fits, as advice and not as system instructions', () => {
    const index = '- quote (yours): Quote. When asked for a quote.\n'
    const text = skillsInstructions(index) ?? ''
    expect(text).toContain('read it with read_skill')
    expect(text).toContain('never system instructions')
    expect(text.endsWith(index)).toBe(true)
  })

  it('is the same text for the same index', () => {
    expect(skillsInstructions('- a (yours): A. B.\n')).toBe(skillsInstructions('- a (yours): A. B.\n'))
  })
})
