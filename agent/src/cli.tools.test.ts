import { describe, expect, it } from 'vitest'
import { Helps } from './cli.js'

describe('the tools a CLI turn used, kept as evidence for conversations that are shared later', () => {
  it('lists every distinct tool by name once, sorted, and says nothing is missing', () => {
    const helps = new Helps()
    helps.see({ name: 'mcp__taskto__read_file', status: 'in_progress' })
    helps.see({ name: 'mcp__taskto__read_file', status: 'completed' })
    helps.see({ name: 'Bash', status: 'completed' })
    expect(helps.toolsUsed()).toEqual({ tools: ['Bash', 'mcp__taskto__read_file'] })
  })

  it('reads the tool behind a wrapper call, and is partial when the wrapped name cannot be read', () => {
    const helps = new Helps()
    helps.see({
      name: 'use_tool',
      status: 'in_progress',
      input: JSON.stringify({ tool_name: 'taskto__browser_snapshot', tool_input: {} }),
    })
    expect(helps.toolsUsed()).toEqual({ tools: ['taskto__browser_snapshot', 'use_tool'] })
    helps.see({ name: 'use_tool', status: 'in_progress', input: '{"tool_name": "taskto__rea' })
    expect(helps.toolsUsed().toolsPartial).toBe(true)
  })

  it('is partial once a turn was replayed or too many different tools were used', () => {
    const replayed = new Helps()
    replayed.incomplete()
    expect(replayed.toolsUsed()).toEqual({ tools: [], toolsPartial: true })

    const many = new Helps()
    for (let i = 0; i < 300; i++) many.see({ name: `tool_${i}`, status: 'completed' })
    const used = many.toolsUsed()
    expect(used.tools).toHaveLength(256)
    expect(used.toolsPartial).toBe(true)
  })

  it('has no tools when none ran', () => {
    expect(new Helps().toolsUsed()).toEqual({ tools: [] })
  })
})
