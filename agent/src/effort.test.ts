import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { AgentDoc, type ConversationId, createRegistry, Harness } from '@earendil-works/pi-durable'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { validEffort, writeEffort } from './effort.js'
import { installProviders } from './providers.js'
import { openHarnessStorage } from './storage.js'

const context = BACKGROUND_CONTEXT

describe('validEffort', () => {
  it.each(['', 'low', 'medium', 'high'])('accepts %j', (value) => {
    expect(validEffort(value)).toBe(true)
  })

  it.each(['xhigh', 'max', 'off', 'default', 'High', ' low', 'low\n'])('refuses %j', (value) => {
    expect(validEffort(value)).toBe(false)
  })

  it.each([undefined, null, 1, {}, ['low']])('refuses a value that is not a string: %j', (value) => {
    expect(validEffort(value)).toBe(false)
  })
})

describe('writeEffort', () => {
  let dir: string
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-effort-'))
  })
  afterEach(() => rmSync(dir, { recursive: true, force: true }))

  const open = async () => {
    const models = createModels()
    const catalog = installProviders(models, [{ kind: 'script', id: 'script', name: 'Script' }])
    const harness = await Harness.open(
      await openHarnessStorage(join(dir, 'agent.db')),
      { models, registry: createRegistry(), identity: { attribution: null } },
      context,
    )
    const created = await harness.createConversation(
      { ownership: { kind: 'ownerless' }, ...(catalog.default ? { agent: { model: catalog.default } } : {}) },
      context,
    )
    const conversation = await harness.conversation(created.id as ConversationId, context)
    if (!conversation) throw new Error('the conversation was not created')
    const state = () =>
      conversation.commit(async (tx) => {
        const doc = await tx.doc(AgentDoc, conversation.id)
        return { level: doc.thinkingLevel, model: { provider: doc.model?.provider, modelId: doc.model?.modelId } }
      }, context)
    const level = async () => (await state()).level
    const write = (effort: Parameters<typeof writeEffort>[2]) =>
      conversation.commit(async (tx) => writeEffort(tx, conversation.id, effort, false), context)
    return { harness, level, write, state, model: catalog.default }
  }

  it('sets the thinking level, changes it and clears it', async () => {
    const { harness, level, write } = await open()
    try {
      expect(await level()).toBeUndefined()
      await write('high')
      expect(await level()).toBe('high')
      await write('low')
      expect(await level()).toBe('low')
      await write('')
      expect(await level()).toBeUndefined()
    } finally {
      await harness.close(context)
    }
  })

  it('leaves the model alone', async () => {
    const { harness, state, write, model } = await open()
    try {
      await write('medium')
      const after = await state()
      expect(after.level).toBe('medium')
      expect(after.model).toEqual({ provider: model?.provider, modelId: model?.modelId })
      expect(model).not.toBeNull()
    } finally {
      await harness.close(context)
    }
  })
})
