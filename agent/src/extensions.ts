import type { createRegistry } from '@earendil-works/pi-durable'
import { AgentSection } from './agent.js'
import { cliTools } from './cli.js'
import { ComputerSessions } from './computer-model.js'
import { EffortExtension } from './effort.js'
import { LanguageSection } from './language.js'
import { memoryExtension } from './memory.js'
import { ReplySection } from './reply.js'
import { SkillsSection } from './skills.js'
import { SpeakerExtension } from './speaker.js'
import { tasktoTools } from './taskto-tools.js'
import { TodaySection } from './today.js'
import { ToolPolicyExtension } from './tool-policy.js'
import { SpikeTools } from './tools.js'

export type ExtensionOptions = {
  spikeTools: boolean
  toolsSocket: string | undefined
  browser: boolean
  messagesOf: Parameters<typeof cliTools>[1]
}

export function installExtensions(registry: Pick<ReturnType<typeof createRegistry>, 'install'>, o: ExtensionOptions) {
  if (o.spikeTools) registry.install(SpikeTools)
  registry.install(LanguageSection)
  registry.install(TodaySection)
  registry.install(ReplySection)
  registry.install(SpeakerExtension)
  registry.install(AgentSection)
  registry.install(SkillsSection)
  registry.install(EffortExtension)
  if (o.toolsSocket) {
    registry.install(tasktoTools(o.toolsSocket, { browser: o.browser }))
    registry.install(cliTools(o.toolsSocket, o.messagesOf))
    registry.install(ToolPolicyExtension)
    registry.install(memoryExtension(o.toolsSocket))
    registry.install(ComputerSessions)
  }
}
