import type { ToolSpec } from './taskto-tools.js'

export const testHooks = {
  scriptFailures: false,
  walBusyMs: undefined as (() => number | undefined) | undefined,
  spikeTools: false,
  approvalPollMs: undefined as number | undefined,
  approvalLifeMs: undefined as number | undefined,
  extraToolSpecs: [] as ToolSpec[],
  beforeModelWrite: undefined as (() => Promise<void>) | undefined,
  beforeContinueWrite: undefined as (() => Promise<void>) | undefined,
  afterContinueWrite: undefined as (() => void) | undefined,
  duringContinueCommit: undefined as (() => Promise<void>) | undefined,
  afterAdmitCheck: undefined as (() => Promise<void>) | undefined,
  beforeContinueReply: undefined as (() => Promise<void>) | undefined,
}
