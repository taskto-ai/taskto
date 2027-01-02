import type * as Api from './api'
import type * as Gen from './api.gen'
import type { Check } from './contract'
import type { ChildAccountList, Family } from './conversations/Children'
import type { TurnMetrics } from './conversations/transcript'
import type * as Notifications from './notifications/api'
import type * as Waiting from './waiting/api'

type Is<T extends true> = T

export type Contract = [
  Is<Check<Gen.Me, Api.Me>>,
  Is<Check<Gen.Workspace, Api.Workspace>>,
  Is<Check<Gen.Checklist, Api.Checklist>>,
  Is<Check<Gen.WaitingList, Waiting.WaitingList>>,
  Is<Check<Gen.WorkspacePublications, Api.WorkspacePublications>>,
  Is<Check<Gen.Member, Api.Member>>,
  Is<Check<Gen.Invite, Api.Invite>>,
  Is<Check<Gen.InviteCreated, Api.InviteCreated>>,
  Is<Check<Gen.TokenCreated, Api.TokenCreated>>,
  Is<Check<Gen.TokenList, Api.TokenList>>,
  Is<Check<Gen.FoundSignInList, Api.FoundSignInList>>,
  Is<Check<Gen.FoundActionPage, Api.FoundActionPage>>,
  Is<Check<Gen.AssistantConsent, Api.AssistantConsent>>,
  Is<Check<Gen.LoginMethods, Api.LoginMethods>>,
  Is<Check<Gen.DesktopReturn, Api.DesktopReturn>>,
  Is<Check<Gen.DesktopAccount, Api.DesktopAccount>>,
  Is<Check<Gen.DeletionStatus, Api.DeletionStatus, 'method' | 'blockers[]'>>,
  Is<Check<Gen.Space, Api.Space>>,
  Is<Check<Gen.SpaceDeletion, Api.SpaceDeletion>>,
  Is<Check<Gen.WorkspaceDeletion, Api.WorkspaceDeletion>>,
  Is<Check<Gen.Board, Api.Board>>,
  Is<Check<Gen.Card, Api.Card, 'assignee.id'>>,
  Is<Check<Gen.CardThread, Api.CardWithThread, 'assignee.id'>>,
  Is<Check<Gen.BoardsAuthor, NonNullable<Api.Author>>>,
  Is<Check<Gen.Conversation, Api.Conversation>>,
  Is<Check<Gen.ChatPreferences, Api.ChatPreferences>>,
  Is<Check<Gen.ConversationDetail, Api.ConversationDetail>>,
  Is<Check<Gen.ConversationFamily, Family>>,
  Is<Check<Gen.ChildAccountList, ChildAccountList>>,
  Is<Check<Gen.ConversationListItem, Api.ConversationListItem>>,
  Is<Check<Gen.RecentConversations, Api.RecentConversations>>,
  Is<Check<Gen.SwitchingState, Api.CliSwitching, 'queue[].model_id'>>,
  Is<Check<Gen.CliQuestions, Api.CliQuestions>>,
  Is<Check<Gen.ConversationMember, Api.ConversationMember>>,
  Is<Check<Gen.ConversationMembers, Api.ConversationMembers>>,
  Is<Check<Gen.ContinueModels, Api.ContinueModels>>,
  Is<Check<Gen.LimitWaitStatus, Api.LimitWaitStatus>>,
  Is<Check<Gen.TurnMetrics, TurnMetrics>>,
  Is<Check<Gen.NotificationItem, Notifications.NotificationItem>>,
  Is<Check<Gen.NotificationList, Notifications.NotificationList>>,
  Is<Check<Gen.App, Api.App>>,
  Is<Check<Gen.AppAccess, Api.AppAccess>>,
  Is<Check<Gen.AppRelease, Api.AppRelease>>,
  Is<Check<Gen.AppsField, Api.AppField>>,
  Is<Check<Gen.AppRecord, Api.AppRecord>>,
  Is<Check<Gen.RecordVersion, Api.RecordVersion>>,
  Is<Check<Gen.RecordHistory, Api.RecordHistory>>,
  Is<Check<Gen.AppEffect, Api.AppEffect>>,
  Is<Check<Gen.AppEffectList, Api.AppEffectList>>,
  Is<Check<Gen.EffectTarget, Api.EffectTarget>>,
  Is<Check<Gen.OfflineApp, Api.OfflineApp>>,
  Is<Check<Gen.AppTemplate, Api.AppTemplate>>,
  Is<Check<Gen.Widget, Api.Widget>>,
  Is<Check<Gen.HomeItem, Api.HomeItem>>,
  Is<Check<Gen.HomeView, Api.HomeView>>,
  Is<Check<Gen.BrowserStatus, Api.BrowserStatus>>,
  Is<Check<Gen.DeskChanged, Api.DeskChanged>>,
  Is<Check<Gen.AvailableApp, Api.AvailableApp>>,
  Is<Check<Gen.Integration, Api.Integration>>,
  Is<Check<Gen.AppsContract, Api.IntegrationContract>>,
  Is<Check<Gen.AppsSlotStatus, Api.SlotStatus>>,
  Is<Check<Gen.AppIntegrationStatus, Api.IntegrationStatus>>,
  Is<Check<Gen.AppIntegrationApproval, Api.IntegrationApproval>>,
  Is<Check<Gen.AppIntegrationApprovalList, Api.IntegrationApprovalList>>,
  Is<Check<Gen.AppsDataSourceSlotStatus, Api.DataSourceSlotStatus>>,
  Is<Check<Gen.AppDataSourceStatus, Api.DataSourceStatus>>,
  Is<Check<Gen.AppDataSourceApproval, Api.DataSourceApproval>>,
  Is<Check<Gen.AppDataSourceApprovalList, Api.DataSourceApprovalList>>,
  Is<Check<Gen.Skill, Api.Skill>>,
  Is<Check<Gen.VaultSharedEntry, Api.VaultSharedEntry>>,
  Is<Check<Gen.VaultSharedList, Api.VaultSharedList>>,
  Is<Check<Gen.VaultCard, Api.VaultCard>>,
  Is<Check<Gen.VaultSaved, Api.VaultSaved>>,
  Is<Check<Gen.VaultList, Api.VaultList>>,
  Is<Check<Gen.VaultEntry, Api.VaultEntry>>,
  Is<Check<Gen.SkillList, Api.SkillList>>,
  Is<Check<Gen.FolderSkill, Api.FolderSkill>>,
  Is<Check<Gen.FolderSkillApproval, Api.FolderSkillApproval>>,
  Is<Check<Gen.FolderSkillApprovalList, Api.FolderSkillApprovalList>>,
  Is<Check<Gen.Routine, Api.Routine, 'notify' | 'last_run.state' | 'paused_reason' | 'last_check.state'>>,
  Is<Check<Gen.RoutineCheck, Api.RoutineCheck, 'state'>>,
  Is<Check<Gen.RoutineFix, Api.RoutineFix, 'paused_reason' | 'last_run.state' | 'last_check.state'>>,
  Is<Check<Gen.AdminRoutine, Api.AdminRoutine, 'paused_reason' | 'last_run.state' | 'last_check.state'>>,
  Is<Check<Gen.RoutineRun, Api.RoutineRun, 'state'>>,
  Is<
    Check<
      Gen.RoutineList,
      Api.RoutineList,
      'routines[].notify' | 'routines[].last_run.state' | 'routines[].paused_reason' | 'routines[].last_check.state'
    >
  >,
  Is<Check<Gen.RoutineCodingAgentList, Api.RoutineCodingAgentList>>,
  Is<Check<Gen.RoutineRuns, Api.RoutineRuns, 'runs[].state'>>,
  Is<Check<Gen.RoutineRunReview, Api.RoutineRunReview, 'run.state'>>,
  Is<Check<Gen.CapacityReport, Api.CapacityReport>>,
  Is<Check<Gen.UsagePrices, Api.UsagePrices>>,
  Is<Check<Gen.UsageInvoiceReport, Api.UsageInvoiceReport>>,
  Is<Check<Gen.AdoptionSettings, Api.AdoptionSettings>>,
  Is<Check<Gen.AdoptionSettingsChanged, Api.AdoptionSettingsChanged>>,
  Is<
    Check<
      Gen.AdoptionReport,
      Api.AdoptionReport,
      | 'workspace.usage.members.status'
      | 'workspace.usage.agent_users.status'
      | 'workspace.usage.turns.status'
      | 'workspace.usage.input_tokens.status'
      | 'workspace.usage.output_tokens.status'
      | 'workspace.usage.estimate.basis'
      | 'workspace.created.apps.total.status'
      | 'workspace.created.apps.by_agent.status'
      | 'workspace.created.apps.by_person.status'
      | 'workspace.created.cards.total.status'
      | 'workspace.created.cards.by_agent.status'
      | 'workspace.created.cards.by_person.status'
      | 'workspace.conversations.total.status'
      | 'workspace.conversations.manual.status'
      | 'workspace.conversations.app.status'
      | 'workspace.conversations.routine.status'
      | 'groups[].status'
    >
  >,
  Is<Check<Gen.UploadScanSetting, Api.UploadScanSetting, 'mode'>>,
  Is<Check<Gen.LinkPreview, Api.LinkPreview>>,
  Is<Check<Gen.StarterPackList, Api.StarterPackList>>,
  Is<Check<Gen.StarterPackPlan, Api.StarterPackPlan>>,
  Is<Check<Gen.StarterPackResult, Api.StarterPackResult>>,
  Is<Check<Gen.SecretscanFinding, Api.SecretFinding>>,
  Is<Check<Gen.UsageInvoiceRow, Api.UsageInvoiceRow>>,
  Is<Check<Gen.UsageinvoicesFigure, Api.UsageInvoiceFigure>>,
  Is<Check<Gen.BudgetOverview, Api.BudgetOverview>>,
  Is<Check<Gen.BudgetsPerson, Api.BudgetPerson>>,
  Is<Check<Gen.BudgetMine, Api.BudgetMine>>,
  Is<Check<Gen.BudgetGroupCaps, Api.BudgetGroupCaps>>,
  Is<Check<Gen.BudgetsGroupCap, Api.BudgetGroupCap>>,
  Is<Check<Gen.UsagePricesChange, Api.UsagePricesChange>>,
  Is<Check<Gen.UsageEstimate, Api.UsageEstimate, 'unpriced[].reason' | 'priced[].price_source'>>,
  Is<Check<Gen.WorkspaceDirectory, Api.WorkspaceDirectory>>,
  Is<Check<Gen.CLIWorkerTurns, Api.CLIWorkerTurns>>,
  Is<Check<Gen.OrganizationState, Api.OrganizationState>>,
  Is<Check<Gen.OrganizationAdmin, Api.OrganizationAdmin>>,
  Is<Check<Gen.OrganizationView, Api.OrganizationView>>,
  Is<Check<Gen.OrganizationMembers, Api.OrganizationMembers>>,
  Is<Check<Gen.ServerSettingsImpact, Api.ServerSettingsImpact, 'over[].unit' | 'removals[].unit'>>,
  Is<Check<Gen.CLIAccount, Api.CliAccount>>,
  Is<
    Check<
      Gen.ComputerAgents,
      Api.ComputerAgents,
      'blocked' | 'computers[].state' | 'computers[].agents[].state' | 'computers[].agents[].cli'
    >
  >,
  Is<Check<Gen.NodeActivity, Api.NodeActivity, 'state' | 'report.running[].kind'>>,
  Is<Check<Gen.DictationStatus, Api.DictationStatus, 'local.state'>>,
]
