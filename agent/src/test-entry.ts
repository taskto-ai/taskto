import { existsSync } from 'node:fs'
import type { ToolSpec } from './taskto-tools.js'
import { testHooks } from './test-hooks.js'

const noArguments = { type: 'object', properties: {}, additionalProperties: false } as ToolSpec['input_schema']

testHooks.spikeTools = true
testHooks.scriptFailures = true
testHooks.extraToolSpecs = [
  {
    name: 'fixture_flagged',
    description: 'A fixture',
    read_only: true,
    class: 'read',
    conversation_only: true,
    input_schema: noArguments,
  },
  {
    name: 'browser_unflagged',
    description: 'A fixture',
    read_only: true,
    class: 'read',
    input_schema: noArguments,
  },
]

const approvalPollMs = Number(process.env.TASKTO_AGENT_TEST_APPROVAL_POLL_MS ?? 0)
if (approvalPollMs > 0) testHooks.approvalPollMs = approvalPollMs

const walBusyMs = Number(process.env.TASKTO_AGENT_TEST_WAL_BUSY_MS ?? 0)
const walBusyWhileFile = process.env.TASKTO_AGENT_TEST_WAL_BUSY_WHILE_FILE
if (walBusyMs > 0) {
  testHooks.walBusyMs = () => (walBusyWhileFile && !existsSync(walBusyWhileFile) ? undefined : walBusyMs)
}

const modelPauseMs = Number(process.env.TASKTO_AGENT_TEST_MODEL_PAUSE_MS ?? 0)
if (modelPauseMs > 0) {
  testHooks.beforeModelWrite = () => {
    console.error('test: the model write is waiting before its commit')
    return new Promise((resolve) => setTimeout(resolve, modelPauseMs))
  }
}

const modelReleaseFile = process.env.TASKTO_AGENT_TEST_MODEL_RELEASE_FILE
if (modelReleaseFile) {
  testHooks.beforeModelWrite = async () => {
    console.error('test: the model write is waiting before its commit')
    while (!existsSync(modelReleaseFile)) await new Promise((resolve) => setTimeout(resolve, 10))
  }
}

const continuePauseMs = Number(process.env.TASKTO_AGENT_TEST_CONTINUE_PAUSE_MS ?? 0)
if (continuePauseMs > 0) {
  testHooks.beforeContinueWrite = () => {
    console.error('test: the continue is waiting before its commit')
    return new Promise((resolve) => setTimeout(resolve, continuePauseMs))
  }
}

const continueGate = process.env.TASKTO_AGENT_TEST_CONTINUE_GATE
if (continueGate) {
  let passed = Number(process.env.TASKTO_AGENT_TEST_CONTINUE_PASS ?? 0)
  const waitForGate = async () => {
    if (passed > 0) {
      passed -= 1
      return
    }
    console.error('test: the continue is waiting before its commit')
    while (!existsSync(continueGate)) await new Promise((resolve) => setTimeout(resolve, 10))
  }
  const stage = process.env.TASKTO_AGENT_TEST_CONTINUE_STAGE ?? 'before-write'
  if (stage === 'before-write') testHooks.beforeContinueWrite = waitForGate
  if (stage === 'in-commit') testHooks.duringContinueCommit = waitForGate
  if (stage === 'after-check') testHooks.afterAdmitCheck = waitForGate
  if (stage === 'before-reply') testHooks.beforeContinueReply = waitForGate
  testHooks.afterContinueWrite = () => console.error('test: the continue ended')
}

await import('./index.js')
