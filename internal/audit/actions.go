package audit

const (
	SharedKeyAdded   = "shared_key_added"
	SharedKeyRemoved = "shared_key_removed"
	SharedKeyChanged = "shared_key_changed"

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

	AccessTokenCreated      = "access_token_created"
	AccessTokenScopeChanged = "access_token_scope_changed"
	AccessTokenRevoked      = "access_token_revoked"
	AccessTokenUsed         = "access_token_used"

	SpaceCreated           = "space_created"
	SpaceUpdated           = "space_updated"
	SpaceMemberAdded       = "space_member_added"
	SpaceMemberRoleChanged = "space_member_role_changed"
	SpaceMemberRemoved     = "space_member_removed"

	ConversationShared       = "conversation_shared"
	ConversationShareChanged = "conversation_share_changed"
	ConversationUnshared     = "conversation_unshared"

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
	IntegrationConnectionCreated = "integration_connection_created"
	IntegrationEventRetried      = "integration_event_retried"

	ServerUpdateRequested = "server_update_requested"
	AppGalleryRefreshed   = "app_gallery_refreshed"

	ServerSettingChanged = "server_setting_changed"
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

	SkillCreated = "skill_created"
	SkillUpdated = "skill_updated"
	SkillRemoved = "skill_removed"

	NodePairingCreated    = "node_pairing_created"
	NodePaired            = "node_paired"
	NodeRemoved           = "node_removed"
	NodeWorkspacesChanged = "node_workspaces_changed"

	BrowserLocationChanged = "browser_location_changed"
	BrowserRouteChanged    = "browser_route_changed"

	PublicationAccessChanged = "publication_access_changed"
	PublicationCreated       = "publication_created"
	PublicationUpdated       = "publication_updated"
	PublicationRevoked       = "publication_revoked"

	CollectionLinkCreated = "collection_link_created"
	CollectionLinkRevoked = "collection_link_revoked"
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
	TargetSkill          = "skill"
	TargetPublication    = "publication"
	TargetCollectionLink = "collection_link"
)
