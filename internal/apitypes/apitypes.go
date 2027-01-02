package apitypes

//go:generate go run ./generate

import (
	"reflect"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/adoption"
	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentprivate"
	"taskto.ai/taskto/internal/agentprofiles"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auditretention"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/capacity"
	"taskto.ai/taskto/internal/checklist"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/desk"
	"taskto.ai/taskto/internal/deskterm"
	"taskto.ai/taskto/internal/dictation"
	"taskto.ai/taskto/internal/directory"
	"taskto.ai/taskto/internal/doccomments"
	"taskto.ai/taskto/internal/docpins"
	"taskto.ai/taskto/internal/gallery"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/legalholds"
	"taskto.ai/taskto/internal/linkpreview"
	"taskto.ai/taskto/internal/loadstats"
	"taskto.ai/taskto/internal/localterm"
	"taskto.ai/taskto/internal/memory"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/offboarding"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/publish"
	"taskto.ai/taskto/internal/recordstore"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/scim"
	"taskto.ai/taskto/internal/scimgroups"
	"taskto.ai/taskto/internal/search"
	"taskto.ai/taskto/internal/serversettings"
	"taskto.ai/taskto/internal/skills"
	"taskto.ai/taskto/internal/spacedeletion"
	"taskto.ai/taskto/internal/spaceretention"
	"taskto.ai/taskto/internal/speech"
	"taskto.ai/taskto/internal/starterpacks"
	"taskto.ai/taskto/internal/updatestatus"
	"taskto.ai/taskto/internal/uploadscan"
	"taskto.ai/taskto/internal/usageinvoices"
	"taskto.ai/taskto/internal/usageprices"
	"taskto.ai/taskto/internal/vault"
	"taskto.ai/taskto/internal/waiting"
	"taskto.ai/taskto/internal/whiteboard"
	"taskto.ai/taskto/internal/workspacedeletion"
	"taskto.ai/taskto/internal/workspacedirectory"
)

type Health struct {
	Status            string   `json:"status"`
	Version           string   `json:"version"`
	Database          string   `json:"database"`
	Agent             string   `json:"agent"`
	AgentAfterRestart string   `json:"agent_after_restart,omitempty"`
	Ready             bool     `json:"ready"`
	Warming           []string `json:"warming" apitypes:"nonnull"`
	Failed            []string `json:"failed" apitypes:"nonnull"`
}

type Readiness struct {
	Ready   bool     `json:"ready"`
	Warming []string `json:"warming" apitypes:"nonnull"`
	Failed  []string `json:"failed" apitypes:"nonnull"`
}

type ServerDiagnostics struct {
	DatabaseReachable bool   `json:"database_reachable"`
	Agent             string `json:"agent"`
	Backup            string `json:"backup"`
}

type ExportStarted struct {
	Download  string `json:"download"`
	ExpiresIn int    `json:"expires_in"`
}

type HostChecklist struct {
	Done []string `json:"done"`
}

type BackupReport struct {
	Health backup.Health `json:"health"`
	*backup.Status
}

type ReleaseNote struct {
	Version    string            `json:"version"`
	Highlights map[string]string `json:"highlights"`
}

type ReleaseNotes struct {
	Notes  []ReleaseNote `json:"notes"`
	Before string        `json:"before,omitempty"`
}

type Root struct {
	Name string
	Type reflect.Type
}

func root[T any](name string) Root { return Root{Name: name, Type: reflect.TypeFor[T]()} }

const Output = "../../web/src/api.gen.ts"

func Roots() []Root {
	return []Root{
		root[ExportStarted]("ExportStarted"),
		root[access.AppRolePreview]("AppRolePreview"),
		root[Health]("Health"),
		root[Readiness]("Readiness"),
		root[ServerDiagnostics]("ServerDiagnostics"),
		root[speech.Status]("SpeechStatus"),
		root[dictation.StatusReply]("DictationStatus"),
		root[serversettings.List]("ServerSettings"),
		root[serversettings.Branding]("Branding"),
		root[serversettings.RestartStarted]("ServerRestartStarted"),
		root[serversettings.Impact]("ServerSettingsImpact"),
		root[serversettings.Preview]("ServerSettingsProxyPreview"),
		root[serversettings.ProviderList]("SSOProviderList"),
		root[scimgroups.Mappings]("SCIMMappings"),
		root[conversations.QuestionList]("CliQuestions"),
		root[auth.Me]("Me"),
		root[auth.Membership]("Workspace"),
		root[auth.WorkspaceNameChanged]("WorkspaceNameChanged"),
		root[auth.Member]("Member"),
		root[auth.Invite]("Invite"),
		root[auth.OrganizationState]("OrganizationState"),
		root[auth.OrganizationAdmin]("OrganizationAdmin"),
		root[auth.OrganizationView]("OrganizationView"),
		root[auth.OrganizationMembers]("OrganizationMembers"),
		root[auth.Token]("Token"),
		root[auth.TokenList]("TokenList"),
		root[auth.AssistantConsent]("AssistantConsent"),
		root[auth.LoginMethods]("LoginMethods"),
		root[auth.DesktopReturn]("DesktopReturn"),
		root[auth.DesktopAccount]("DesktopAccount"),
		root[auth.InviteCreated]("InviteCreated"),
		root[auth.TokenCreated]("TokenCreated"),
		root[auth.FoundSignInList]("FoundSignInList"),
		root[auth.FoundActionPage]("FoundActionPage"),
		root[auth.DeletionStatus]("DeletionStatus"),
		root[auth.DeletionReply]("DeletionReply"),
		root[auth.PendingDeletion]("PendingDeletion"),

		root[access.Space]("Space"),
		root[access.AppAccess]("AppAccess"),
		root[access.SpaceAccessRequest]("SpaceAccessRequest"),
		root[access.SpaceAccessRequestList]("SpaceAccessRequestList"),
		root[knowledge.Entry]("DocEntry"),
		root[knowledge.CopyRequest]("CopyRequest"),
		root[knowledge.Result]("DocResult"),
		root[knowledge.FolderDeletionPreview]("FolderDeletionPreview"),
		root[knowledge.DocReply]("Doc"),
		root[knowledge.RecentDocumentList]("RecentDocumentList"),
		root[knowledge.RecentFileList]("RecentFileList"),
		root[knowledge.DeletedDocumentList]("DeletedDocumentList"),
		root[knowledge.Removed]("RemovedVersions"),
		root[knowledge.RemovalPreview]("RemovalPreview"),
		root[doccomments.List]("DocumentCommentList"),
		root[doccomments.CreateRequest]("DocumentCommentCreate"),
		root[doccomments.Created]("DocumentCommentCreated"),
		root[doccomments.ResolveRequest]("DocumentCommentResolve"),
		root[whiteboard.Snapshot]("WhiteboardSnapshot"),
		root[whiteboard.OpsReply]("WhiteboardOpsReply"),
		root[whiteboard.Image]("WhiteboardImage"),

		root[boards.Board]("Board"),
		root[boards.Card]("Card"),
		root[boards.Comment]("Comment"),
		root[boards.Thread]("CardThread"),

		root[conversations.TrashList]("ConversationTrash"),
		root[conversations.TrashItem]("ConversationTrashItem"),
		root[conversations.Conversation]("Conversation"),
		root[conversations.ChatPreferences]("ChatPreferences"),
		root[conversations.ConversationDetail]("ConversationDetail"),
		root[conversations.Family]("ConversationFamily"),
		root[conversations.ChildAccountList]("ChildAccountList"),
		root[conversations.ConversationFileReads]("ConversationFileReads"),
		root[conversations.ConversationFileRead]("ConversationFileRead"),
		root[conversations.ConversationListItem]("ConversationListItem"),
		root[conversations.RecentConversations]("RecentConversations"),
		root[conversations.SharedSearchPage]("SharedSearchPage"),
		root[conversations.SharedSearchResult]("SharedSearchResult"),
		root[conversations.SharedSearchPiece]("SharedSearchPiece"),
		root[conversations.Reminder]("ConversationReminder"),
		root[conversations.Suggestion]("ConversationSuggestion"),
		root[conversations.Suggestions]("ConversationSuggestions"),
		root[conversations.Members]("ConversationMembers"),
		root[conversations.ShareAvailability]("ConversationShareAvailability"),
		root[conversations.Member]("ConversationMember"),
		root[conversations.ConversationOrigin]("ConversationOrigin"),
		root[conversations.SendReply]("SendReply"),
		root[conversations.SubmissionReply]("SubmissionReply"),
		root[conversations.ReplyLocator]("ReplyLocator"),
		root[conversations.EntriesPage]("ConversationEntriesPage"),
		root[conversations.TurnMetrics]("TurnMetrics"),
		root[conversations.ContinueModels]("ContinueModels"),
		root[conversations.LimitWaitStatus]("LimitWaitStatus"),
		root[providers.ModelList]("ProviderModelList"),
		root[providers.ModelsReply]("ModelsReply"),
		root[conversations.NoteReply]("NoteReply"),
		root[cliaccounts.SwitchingState]("SwitchingState"),
		root[cliaccounts.Account]("CLIAccount"),
		root[cliaccounts.ComputerAgents]("ComputerAgents"),
		root[cliaccounts.TerminalList]("TerminalList"),
		root[localterm.List]("LocalTerminalList"),
		root[localterm.Folder]("LocalTerminalFolder"),
		root[localterm.Terminal]("LocalTerminal"),
		root[localterm.Opened]("LocalTerminalOpened"),
		root[cliaccounts.TerminalEvent]("TerminalEvent"),
		root[notifications.Item]("NotificationItem"),
		root[notifications.List]("NotificationList"),

		root[apps.App]("App"),
		root[apps.Release]("AppRelease"),
		root[apps.ReleaseList]("AppReleaseList"),
		root[apps.Record]("AppRecord"),
		root[apps.Version]("RecordVersion"),
		root[apps.History]("RecordHistory"),
		root[apps.EffectView]("AppEffect"),
		root[apps.EffectList]("AppEffectList"),
		root[apps.EffectTarget]("EffectTarget"),
		root[apps.AppSchedule]("AppSchedule"),
		root[apps.AppSchedules]("AppSchedules"),
		root[apps.AppAgentConsent]("AppAgentConsent"),
		root[apps.OfflineApp]("OfflineApp"),
		root[apps.IntegrationStatus]("AppIntegrationStatus"),
		root[apps.IntegrationApproval]("AppIntegrationApproval"),
		root[apps.ApprovalList]("AppIntegrationApprovalList"),
		root[apps.ApprovalCount]("ApprovalCount"),
		root[apps.DataSourceStatus]("AppDataSourceStatus"),
		root[apps.DataSourceApproval]("AppDataSourceApproval"),
		root[apps.DataSourceApprovalList]("AppDataSourceApprovalList"),
		root[apps.TemplateInfo]("AppTemplate"),
		root[apps.GalleryUpdate]("AppGalleryUpdate"),
		root[apps.GalleryReviews]("AppGalleryReviews"),
		root[apps.GallerySubmission]("AppGallerySubmission"),
		root[gallery.Listing]("AppGalleryList"),
		root[scim.TokenStatus]("ScimTokenStatus"),
		root[directory.Status]("DirectoryStatus"),
		root[directory.Started]("DirectoryStarted"),
		root[scim.TokenIssued]("ScimTokenIssued"),
		root[gallery.SkillGalleryList]("SkillGalleryList"),
		root[gallery.GallerySkill]("GallerySkill"),
		root[gallery.SkillInstall]("SkillInstall"),
		root[gallery.ListedApp]("AppGalleryApp"),
		root[apps.Widget]("Widget"),
		root[apps.Pin]("Pin"),
		root[apps.HomeItem]("HomeItem"),
		root[apps.HomeView]("HomeView"),
		root[apps.AvailableApp]("AvailableApp"),
		root[docpins.List]("DocumentPinList"),
		root[checklist.View]("Checklist"),
		root[desk.DeskEdit]("DeskEdit"),
		root[desk.DeskItem]("DeskItem"),
		root[desk.DeskItems]("DeskItems"),
		root[desk.DeskTarget]("DeskTarget"),
		root[desk.Desk]("Desk"),
		root[desk.DeskList]("DeskList"),
		root[desk.DeskSummary]("DeskSummary"),
		root[desk.LayoutWrite]("DeskLayoutWrite"),
		root[desk.DeskChanged]("DeskChanged"),
		root[agentpolicy.Policy]("AgentPolicy"),
		root[agentpolicy.Changed]("AgentPolicyChanged"),
		root[adoption.Settings]("AdoptionSettings"),
		root[adoption.SettingsChanged]("AdoptionSettingsChanged"),
		root[adoption.Overview]("AdoptionReport"),
		root[agentpolicy.SpaceChoices]("AgentPolicySpaces"),
		root[agentpolicy.GroupList]("AgentPolicyGroups"),
		root[agentpolicy.GroupModels]("AgentPolicyGroup"),
		root[agentactivity.Report]("AgentActivity"),
		root[agentactivity.Settings]("AgentActivitySettings"),
		root[agentactivity.Mine]("AgentActivityMine"),
		root[agentactivity.Notice]("AgentActivityNotice"),
		root[offboarding.Report]("OffboardingReport"),
		root[memory.Memory]("Memory"),
		root[memory.Note]("MemoryNote"),
		root[memory.Proposal]("MemoryProposal"),
		root[memory.ChatNotes]("ChatMemory"),
		root[memory.ChatNote]("ChatMemoryNote"),
		root[desk.NewDesk]("NewDesk"),
		root[desk.DeskRename]("DeskRename"),
		root[desk.DeskOrder]("DeskOrder"),

		root[integrations.Integration]("Integration"),
		root[integrations.FileList]("FileList"),
		root[integrations.ManagedConnectStart]("ManagedConnectStart"),
		root[integrations.ManagedConnectResult]("ManagedConnectResult"),
		root[integrations.ConnectionStatus]("IntegrationConnectionStatus"),
		root[integrations.FileSendRequest]("FileSendRequest"),
		root[integrations.FileItem]("FileItem"),
		root[integrations.SpaceIntegration]("SpaceIntegration"),
		root[integrations.Registry]("IntegrationRegistry"),
		root[integrations.PaymentLinkOutcomes]("PaymentLinkOutcomes"),
		root[integrations.ConnectStart]("IntegrationConnectStart"),
		root[integrations.CheckResult]("IntegrationCheck"),

		root[nodes.NodePairing]("NodePairing"),
		root[nodes.NodeList]("NodeList"),
		root[nodes.NodeFolders]("NodeFolders"),
		root[nodes.NodeActivity]("NodeActivity"),
		root[nodes.ComputerTerminals]("ComputerTerminals"),
		root[nodes.ComputerModels]("ComputerModels"),
		root[nodes.OpenedTerminal]("OpenedTerminal"),
		root[deskterm.Event]("DeskTerminalEvent"),
		root[nodes.Node]("ComputerNode"),
		root[nodes.NodeDoctor]("ComputerDoctor"),
		root[nodes.NodeWait]("NodeWait"),
		root[nodes.NodeWaitList]("NodeWaitList"),
		root[nodes.NodeJob]("NodeJob"),
		root[nodes.NodeJobList]("NodeJobList"),
		root[nodes.NodeWaitOffer]("NodeWaitOffer"),
		root[browser.Location]("BrowserLocation"),
		root[browser.RouteStatus]("BrowserRouteStatus"),
		root[agentbrowser.Status]("BrowserStatus"),

		root[agentprivate.Mark]("AgentPrivateMark"),
		root[agentprivate.MarkList]("AgentPrivateMarkList"),

		root[vault.SharedEntry]("VaultSharedEntry"),
		root[vault.SharedList]("VaultSharedList"),
		root[vault.Card]("VaultCard"),
		root[vault.Saved]("VaultSaved"),
		root[vault.List]("VaultList"),
		root[vault.Entry]("VaultEntry"),

		root[agentprofiles.Profile]("AgentProfile"),
		root[agentprofiles.ProfileList]("AgentProfileList"),
		root[agentprofiles.AvailableAgent]("AvailableAgent"),
		root[agentprofiles.AvailableAgents]("AvailableAgents"),
		root[skills.AvailableSkills]("AvailableSkills"),
		root[skills.AvailableSkill]("AvailableSkill"),
		root[skills.Skill]("Skill"),
		root[skills.SubmissionPreview]("SkillSubmissionPreview"),
		root[skills.ReviewList]("SkillReviewList"),
		root[skills.SkillList]("SkillList"),
		root[skills.FolderSkill]("FolderSkill"),
		root[skills.FolderApproval]("FolderSkillApproval"),
		root[skills.FolderApprovalList]("FolderSkillApprovalList"),
		root[skills.Recommendation]("SkillRecommendation"),
		root[skills.Recommendations]("SkillRecommendations"),

		root[recordstore.CollectionList]("RecordCollectionList"),
		root[recordstore.Collection]("RecordCollection"),
		root[recordstore.CollectionChanged]("RecordCollectionChanged"),
		root[recordstore.Page]("RecordPage"),
		root[recordstore.Record]("StoredRecord"),
		root[recordstore.History]("StoredRecordHistory"),
		root[recordstore.RecordConflict]("RecordConflict"),
		root[routines.Routine]("Routine"),
		root[routines.Run]("RoutineRun"),
		root[routines.RoutineList]("RoutineList"),
		root[routines.RunList]("RoutineRuns"),
		root[routines.RunReview]("RoutineRunReview"),
		root[routines.Check]("RoutineCheck"),
		root[routines.Fix]("RoutineFix"),
		root[routines.AdminRoutine]("AdminRoutine"),
		root[routines.CodingAgentList]("RoutineCodingAgentList"),
		root[routines.CodingAgent]("RoutineCodingAgent"),
		root[routines.CodingAccount]("RoutineCodingAccount"),
		root[routines.AdminRoutineList]("AdminRoutineList"),

		root[publish.Domain]("PublicationDomain"),
		root[publish.AssetList]("PublicationAssets"),
		root[publish.PublishRequest]("PublishRequest"),
		root[publish.PublicationUpdate]("PublicationUpdate"),
		root[publish.UnlockRequest]("UnlockRequest"),
		root[publish.PublicationCreated]("PublicationCreated"),
		root[publish.PublicationList]("PublicationList"),
		root[publish.WorkspacePublications]("WorkspacePublications"),
		root[publish.PublicPage]("PublicPage"),
		root[publish.ChatLink]("ChatLink"),
		root[publish.ChatPreview]("ChatPreview"),
		root[publish.CollectionLinkRequest]("CollectionLinkRequest"),
		root[publish.CollectionLinkCreated]("CollectionLinkCreated"),
		root[publish.CollectionLinkList]("CollectionLinkList"),
		root[publish.PublicCollection]("PublicCollection"),
		root[apps.PublicFormList]("PublicFormList"),

		root[updatestatus.Report]("UpdateReport"),
		root[updatestatus.Requested]("UpdateRequested"),
		root[HostChecklist]("HostChecklist"),
		root[capacity.Report]("CapacityReport"),
		root[loadstats.Report]("LoadReport"),
		root[workspacedirectory.Directory]("WorkspaceDirectory"),
		root[cliaccounts.WorkerStatus]("CLIWorkerStatus"),
		root[cliaccounts.WorkerTurns]("CLIWorkerTurns"),
		root[cliaccounts.WorkerTurnsGone]("CLIWorkerTurnsGone"),
		root[ReleaseNotes]("ReleaseNotes"),
		root[search.PaletteResults]("SearchPalette"),
		root[usageprices.Table]("UsagePrices"),
		root[budgets.Overview]("BudgetOverview"),
		root[budgets.Mine]("BudgetMine"),
		root[budgets.GroupCaps]("BudgetGroupCaps"),
		root[usageprices.Change]("UsagePricesChange"),
		root[usageprices.Estimate]("UsageEstimate"),
		root[usageinvoices.Report]("UsageInvoiceReport"),
		root[usageinvoices.Row]("UsageInvoiceRow"),
		root[legalholds.Hold]("LegalHold"),
		root[legalholds.List]("LegalHoldList"),
		root[legalholds.ReleasePreview]("LegalHoldReleasePreview"),
		root[spacedeletion.Deletion]("SpaceDeletion"),
		root[workspacedeletion.Deletion]("WorkspaceDeletion"),
		root[spaceretention.Window]("SpaceRetention"),
		root[spaceretention.Preview]("SpaceRetentionPreview"),
		root[auditretention.Window]("AuditRetention"),
		root[auditretention.Preview]("AuditRetentionPreview"),
		root[uploadscan.Setting]("UploadScanSetting"),
		root[waiting.List]("WaitingList"),
		root[linkpreview.Card]("LinkPreview"),
		root[starterpacks.Plan]("StarterPackPlan"),
		root[starterpacks.Result]("StarterPackResult"),
		root[starterpacks.Listing]("StarterPackList"),
	}
}
