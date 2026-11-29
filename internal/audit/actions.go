package audit

const (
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

	SSOLoginSucceeded = "sso_login_succeeded"
	SSOLoginFailed    = "sso_login_failed"
	SSOIdentityLinked = "sso_identity_linked"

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

	AccessTokenCreated = "access_token_created"
	AccessTokenRevoked = "access_token_revoked"
	AccessTokenUsed    = "access_token_used"

	SpaceCreated           = "space_created"
	SpaceUpdated           = "space_updated"
	SpaceMemberAdded       = "space_member_added"
	SpaceMemberRoleChanged = "space_member_role_changed"
	SpaceMemberRemoved     = "space_member_removed"

	ConversationShared       = "conversation_shared"
	ConversationShareChanged = "conversation_share_changed"
	ConversationUnshared     = "conversation_unshared"

	DataExportStarted      = "data_export_started"
	WorkspaceExportStarted = "workspace_export_started"

	ProviderAccountCreated   = "provider_account_created"
	ProviderAccountUpdated   = "provider_account_updated"
	ProviderAccountRemoved   = "provider_account_removed"
	SharedCLIAccountCreated  = "shared_cli_account_created"
	SharedCLIAccountUpdated  = "shared_cli_account_updated"
	SharedCLIAccountRemoved  = "shared_cli_account_removed"
	CLIModesChanged          = "cli_account_modes_changed"
	SearchEmbeddingsChanged  = "search_embeddings_changed"
	SearchConsentChanged     = "search_consent_changed"
	DictationSettingsChanged = "dictation_settings_changed"

	IntegrationCreated        = "integration_created"
	IntegrationUpdated        = "integration_updated"
	IntegrationRemoved        = "integration_removed"
	IntegrationDisabled       = "integration_disabled"
	IntegrationEnabled        = "integration_enabled"
	IntegrationSpacesChanged  = "integration_spaces_changed"
	IntegrationSpacesKept     = "integration_spaces_kept"
	IntegrationNewLinkAllowed = "integration_new_link_allowed"
	IntegrationEventRetried   = "integration_event_retried"

	ServerUpdateRequested = "server_update_requested"

	AppIntegrationRequested = "app_integration_requested"
	AppIntegrationApproved  = "app_integration_approved"
	AppIntegrationRejected  = "app_integration_rejected"
	AppIntegrationRevoked   = "app_integration_revoked"

	SkillCreated = "skill_created"
	SkillUpdated = "skill_updated"
	SkillRemoved = "skill_removed"
)

const (
	TargetUser           = "user"
	TargetWorkspace      = "workspace"
	TargetInvite         = "invite"
	TargetAccessToken    = "access_token"
	TargetSpace          = "space"
	TargetProvider       = "provider_account"
	TargetSharedAccount  = "shared_cli_account"
	TargetIntegration    = "integration"
	TargetAppIntegration = "app_integration_approval"
	TargetConversation   = "conversation"
	TargetSkill          = "skill"
)
