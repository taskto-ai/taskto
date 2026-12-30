package audit

const (
	ConnectorAnswersChanged = "connector_answers_changed"
	SharedKeyAdded          = "shared_key_added"
	SharedKeyRemoved        = "shared_key_removed"
	SharedKeyChanged        = "shared_key_changed"

	SetupCompleted         = "setup_completed"
	LoginSucceeded         = "login_succeeded"
	LoginFailed            = "login_failed"
	Logout                 = "logout"
	SessionRevoked         = "session_revoked"
	OtherSessionsRevoked   = "other_sessions_revoked"
	PasswordChanged        = "password_changed"
	PasswordChangeFailed   = "password_change_failed"
	PasswordResetCreated   = "password_reset_created"
	PasswordResetUsed      = "password_reset_used"
	PasswordResetRequested = "password_reset_requested"

	TwoFactorEnabled               = "two_factor_enabled"
	TwoFactorDisabled              = "two_factor_disabled"
	TwoFactorRecoveryCodesReplaced = "two_factor_recovery_codes_replaced"
	TwoFactorCleared               = "two_factor_cleared"
	TwoFactorRequirementChanged    = "two_factor_requirement_changed"

	SSOLoginSucceeded = "sso_login_succeeded"
	SSOLoginFailed    = "sso_login_failed"
	SSOIdentityLinked = "sso_identity_linked"

	DesktopSignInApproved = "desktop_sign_in_approved"
	DesktopSignInUsed     = "desktop_sign_in_used"

	WorkspaceCreated  = "workspace_created"
	WorkspaceUpdated  = "workspace_updated"
	InviteCreated     = "invite_created"
	InviteRevoked     = "invite_revoked"
	InviteEmailed     = "invite_emailed"
	InviteAccepted    = "invite_accepted"
	MemberRoleChanged = "member_role_changed"
	MemberRemoved     = "member_removed"
	MemberDisabled    = "member_disabled"
	MemberEnabled     = "member_enabled"

	AccountDeletionRequested = "account_deletion_requested"
	AccountDeletionCancelled = "account_deletion_cancelled"
	AccountPurged            = "account_purged"

	AssistantRequestDecided      = "assistant_request_decided"
	AssistantConversationManaged = "assistant_conversation_managed"
	AccessTokenCreated           = "access_token_created"
	AccessTokenScopeChanged      = "access_token_scope_changed"
	AccessTokenRevoked           = "access_token_revoked"
	AccessTokenUsed              = "access_token_used"
	AuditExported                = "audit_exported"

	SpaceCreated           = "space_created"
	SpaceUpdated           = "space_updated"
	SpaceMemberAdded       = "space_member_added"
	SpaceMemberRoleChanged = "space_member_role_changed"
	SpaceMemberRemoved     = "space_member_removed"

	ConversationPublished      = "conversation_published"
	ConversationRepublished    = "conversation_republished"
	ConversationWithdrawn      = "conversation_withdrawn"
	ConversationShared         = "conversation_shared"
	ConversationShareChanged   = "conversation_share_changed"
	ConversationUnshared       = "conversation_unshared"
	ConversationTrashed        = "conversation_trashed"
	ConversationRestored       = "conversation_restored"
	ConversationHeldPartsShown = "conversation_held_parts_shown"

	ConversationPermissionsChanged = "conversation_permissions_changed"
	ChatDefaultPermissionChanged   = "chat_default_permission_changed"

	DocumentVersionsRemoved = "document_versions_removed"
	RecordFieldErased       = "record_field_erased"

	AgentPrivateSet     = "agent_private_set"
	AgentPrivateCleared = "agent_private_cleared"

	AllDataExportStarted   = "all_data_export_started"
	DataExportStarted      = "data_export_started"
	WorkspaceExportStarted = "workspace_export_started"

	ProviderAccountCreated    = "provider_account_created"
	ProviderAccountUpdated    = "provider_account_updated"
	ProviderAccountRemoved    = "provider_account_removed"
	SharedCLIAccountCreated   = "shared_cli_account_created"
	SharedCLIAccountUpdated   = "shared_cli_account_updated"
	SharedCLIAccountRemoved   = "shared_cli_account_removed"
	CLIModesChanged           = "cli_account_modes_changed"
	CLIAccountConnected       = "cli_account_connected"
	CLIAccountDisconnected    = "cli_account_disconnected"
	CLIAccountLocationChanged = "cli_account_location_changed"
	SearchEmbeddingsChanged   = "search_embeddings_changed"
	SearchConsentChanged      = "search_consent_changed"
	DictationSettingsChanged  = "dictation_settings_changed"
	SpeechSettingsChanged     = "speech_settings_changed"

	IntegrationCreated           = "integration_created"
	IntegrationUpdated           = "integration_updated"
	IntegrationRemoved           = "integration_removed"
	IntegrationDisabled          = "integration_disabled"
	IntegrationEnabled           = "integration_enabled"
	IntegrationSpacesChanged     = "integration_spaces_changed"
	IntegrationSpacesKept        = "integration_spaces_kept"
	IntegrationNewLinkAllowed    = "integration_new_link_allowed"
	IntegrationConnectionRemoved = "integration_connection_removed"
	IntegrationConnectionCreated = "integration_connection_created"
	IntegrationEventRetried      = "integration_event_retried"

	ServerUpdateRequested = "server_update_requested"
	GalleryReviewed       = "gallery_reviewed"
	GallerySkillSubmitted = "gallery_skill_submitted"
	AppGalleryRefreshed   = "app_gallery_refreshed"

	ServerSettingChanged = "server_setting_changed"
	ServerRestarted      = "server_restart_requested"
	SessionPolicyChanged = "session_policy_changed"
	SSOProviderSaved     = "sso_provider_saved"
	SSOProviderRemoved   = "sso_provider_removed"

	ManagedBrokerAccessSet     = "managed_oauth_credential_set"
	ManagedBrokerAccessCleared = "managed_oauth_credential_cleared"

	AppIntegrationRequested = "app_integration_requested"
	AppIntegrationApproved  = "app_integration_approved"
	AppIntegrationRejected  = "app_integration_rejected"
	AppIntegrationRevoked   = "app_integration_revoked"
	AppDataSourceRequested  = "app_data_source_requested"
	AppDataSourceApproved   = "app_data_source_approved"
	AppDataSourceRejected   = "app_data_source_rejected"
	AppDataSourceRevoked    = "app_data_source_revoked"

	AppAgentConsentGranted = "app_agent_consent_granted"
	AppAgentConsentRevoked = "app_agent_consent_revoked"

	AgentProfileCreated = "agent_profile_created"
	AgentProfileUpdated = "agent_profile_updated"
	AgentProfileRemoved = "agent_profile_removed"

	SkillCreated = "skill_created"
	SkillUpdated = "skill_updated"
	SkillRemoved = "skill_removed"

	NodePairingCreated    = "node_pairing_created"
	NodePaired            = "node_paired"
	NodeRemoved           = "node_removed"
	NodeWorkspacesChanged = "node_workspaces_changed"
	NodeWaitCreated       = "node_wait_created"
	NodeWaitCanceled      = "node_wait_canceled"
	NodeJobStarted        = "node_job_started"
	NodeJobStopped        = "node_job_stopped"
	NodeFolderShared      = "node_folder_shared"
	NodeFolderUnshared    = "node_folder_unshared"
	NodeModelOn           = "node_model_on"
	NodeModelOff          = "node_model_off"
	NodeTerminalChanged   = "node_terminal_changed"
	NodeTerminalOpened    = "node_terminal_opened"
	NodeTerminalEnded     = "node_terminal_ended"

	LocalTerminalOpened = "local_terminal_opened"
	LocalTerminalEnded  = "local_terminal_ended"

	BrowserLocationChanged = "browser_location_changed"
	BrowserRouteChanged    = "browser_route_changed"

	PublicationAccessChanged = "publication_access_changed"
	PublicationCreated       = "publication_created"
	PublicationUpdated       = "publication_updated"
	PublicationRevoked       = "publication_revoked"

	CollectionLinkCreated = "collection_link_created"
	CollectionLinkRevoked = "collection_link_revoked"

	PersonalKeySaved   = "personal_key_saved"
	PersonalKeyDeleted = "personal_key_deleted"

	RoutineCodingAccepted = "routine_coding_accepted"
	RoutineAdminSet       = "routine_admin_set"

	UsagePricesChanged  = "usage_prices_changed"
	UsageBudgetChanged  = "usage_budget_changed"
	UsageInvoiceChanged = "usage_invoice_changed"

	AdoptionSettingsChanged = "adoption_settings_changed"
	AdoptionReportViewed    = "adoption_report_viewed"
	AdoptionReportExported  = "adoption_report_exported"

	LegalHoldPlaced   = "legal_hold_placed"
	LegalHoldReleased = "legal_hold_released"

	SpaceRetentionChanged = "space_retention_changed"

	AuditRetentionChanged = "audit_retention_changed"

	SpaceDeletionRequested = "space_deletion_requested"
	SpaceDeletionCancelled = "space_deletion_cancelled"
	SpaceDeleted           = "space_deleted"

	WorkspaceDeletionRequested = "workspace_deletion_requested"
	WorkspaceDeletionCancelled = "workspace_deletion_cancelled"
	WorkspacePurged            = "workspace_purged"

	UploadScanChanged = "upload_scan_changed"

	UsageGroupBudgetChanged = "usage_group_budget_changed"

	OrganizationCreated          = "organization_created"
	OrganizationWorkspaceAdded   = "organization_workspace_added"
	OrganizationWorkspaceRemoved = "organization_workspace_removed"
	OrganizationAdminGranted     = "organization_admin_granted"
	OrganizationAdminRemoved     = "organization_admin_removed"
	OrganizationDefaultsChanged  = "organization_defaults_changed"

	SCIMTokenCreated = "scim_token_created"
	SCIMTokenRotated = "scim_token_rotated"
	SCIMTokenRevoked = "scim_token_revoked"

	SCIMUserCreated = "scim_user_created"
	SCIMUserUpdated = "scim_user_updated"
	SCIMUserRemoved = "scim_user_removed"
	SCIMUserAdopted = "scim_user_adopted"
	SCIMUserEnabled = "scim_user_enabled"
	SCIMSyncRefused = "scim_sync_refused"

	SCIMGroupCreated = "scim_group_created"
	SCIMGroupChanged = "scim_group_changed"
	SCIMGroupRemoved = "scim_group_removed"
	SCIMGroupMapped  = "scim_group_mapped"
	SCIMGroupApplied = "scim_group_applied"

	DirectoryConnected    = "directory_connected"
	DirectoryDisconnected = "directory_disconnected"

	AgentPolicyChanged         = "agent_policy_changed"
	AgentPolicyGroupChanged    = "agent_policy_group_changed"
	AgentActivityViewed        = "agent_activity_viewed"
	AgentActivityByNameChanged = "agent_activity_by_name_changed"
	OffboardingReportViewed    = "offboarding_report_viewed"

	AgentToolApprovalAnswered = "agent_tool_approval_answered"

	StarterPackApplied = "starter_pack_applied"

	RemovalsReplayed          = "removals_replayed"
	RestoreWithoutRemovalsLog = "restore_without_removals_log"
	AdminGrantedByHost        = "admin_granted_by_host"
)

const (
	TargetUser           = "user"
	TargetNode           = "node"
	TargetWorkspace      = "workspace"
	TargetInvite         = "invite"
	TargetAccessToken    = "access_token"
	TargetSpace          = "space"
	TargetProvider       = "provider_account"
	TargetSharedAccount  = "shared_cli_account"
	TargetIntegration    = "integration"
	TargetAppIntegration = "app_integration_approval"
	TargetAppDataSource  = "app_data_source_approval"
	TargetConversation   = "conversation"
	TargetAgentProfile   = "agent_profile"
	TargetSkill          = "skill"
	TargetPublication    = "publication"
	TargetCollectionLink = "collection_link"
	TargetPersonalKey    = "personal_key"
	TargetRoutine        = "routine"
	TargetOrganization   = "organization"
	TargetSCIMGroup      = "scim_group"
	TargetLegalHold      = "legal_hold"
)
