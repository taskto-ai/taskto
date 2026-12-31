import { merge } from '../../../merge'
import aboutMessages from './about.json'
import actionsMessages from './actions.json'
import adoptionMessages from './adoption.json'
import agentActivityMessages from './agentActivity.json'
import agentPolicyMessages from './agentPolicy.json'
import agentsMessages from './agents.json'
import approvalsMessages from './approvals.json'
import auditMessages from './audit.json'
import budgetsMessages from './budgets.json'
import capacityMessages from './capacity.json'
import chatDefaultsMessages from './chatDefaults.json'
import cliAccountsMessages from './cliAccounts.json'
import commonMessages from './common.json'
import computersMessages from './computers.json'
import connectionsMessages from './connections.json'
import dataMessages from './data.json'
import deleteMessages from './delete.json'
import dictationMessages from './dictation.json'
import eventsMessages from './events.json'
import filterMessages from './filter.json'
import foundSignInsMessages from './foundSignIns.json'
import generalMessages from './general.json'
import groupsMessages from './groups.json'
import helpMessages from './help.json'
import integrationsMessages from './integrations.json'
import invoicesMessages from './invoices.json'
import keysMessages from './keys.json'
import legalHoldsMessages from './legalHolds.json'
import membersMessages from './members.json'
import memoryMessages from './memory.json'
import offboardingMessages from './offboarding.json'
import organizationMessages from './organization.json'
import passwordMessages from './password.json'
import pricesMessages from './prices.json'
import profileMessages from './profile.json'
import providersMessages from './providers.json'
import scopeMessages from './scope.json'
import searchMessages from './search.json'
import serverMessages from './server.json'
import sessionsMessages from './sessions.json'
import sharedCliMessages from './sharedCli.json'
import skillsMessages from './skills.json'
import spacesMessages from './spaces.json'
import starterPacksMessages from './starterPacks.json'
import statusMessages from './status.json'
import storageMessages from './storage.json'
import switchingMessages from './switching.json'
import tabsMessages from './tabs.json'
import tokensMessages from './tokens.json'
import twoFactorMessages from './twoFactor.json'
import unavailableMessages from './unavailable.json'
import voiceMessages from './voice.json'
import workspaceDirectoryMessages from './workspaceDirectory.json'

export default merge(
  aboutMessages,
  actionsMessages,
  adoptionMessages,
  agentActivityMessages,
  agentPolicyMessages,
  agentsMessages,
  approvalsMessages,
  auditMessages,
  budgetsMessages,
  capacityMessages,
  chatDefaultsMessages,
  cliAccountsMessages,
  commonMessages,
  computersMessages,
  connectionsMessages,
  dataMessages,
  deleteMessages,
  dictationMessages,
  eventsMessages,
  filterMessages,
  generalMessages,
  groupsMessages,
  helpMessages,
  integrationsMessages,
  invoicesMessages,
  keysMessages,
  legalHoldsMessages,
  membersMessages,
  memoryMessages,
  offboardingMessages,
  organizationMessages,
  passwordMessages,
  pricesMessages,
  profileMessages,
  providersMessages,
  scopeMessages,
  searchMessages,
  serverMessages,
  foundSignInsMessages,
  sessionsMessages,
  sharedCliMessages,
  skillsMessages,
  spacesMessages,
  starterPacksMessages,
  statusMessages,
  storageMessages,
  switchingMessages,
  tabsMessages,
  tokensMessages,
  twoFactorMessages,
  unavailableMessages,
  voiceMessages,
  workspaceDirectoryMessages,
)
