import { expect, test } from 'vitest'
import { agentIcon } from './agentProfiles'

test('an agent is drawn with its own icon, or with the plane and never the conversations bubble', () => {
  expect(agentIcon('shield')).toBe('shield')
  expect(agentIcon('')).toBe('agent')
  expect(agentIcon('not-an-icon')).toBe('agent')
  expect(agentIcon('conversations')).toBe('agent')
})
