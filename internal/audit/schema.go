package audit

import (
	"fmt"
	"regexp"
	"slices"

	"taskto.ai/taskto/internal/currency"
)

type kind struct {
	name    string
	check   func(v any) (any, error)
	boolean bool
}

var (
	tagRe         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,34}$`)
	hostRe        = regexp.MustCompile(`^[A-Za-z0-9._:\[\]-]{1,255}$`)
	toolNameRe    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	skillNameRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
	packIDRe      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	ssoProviderRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

	settingNameRe  = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)
	settingValueRe = regexp.MustCompile(`^[A-Za-z0-9._-]{0,32}$`)

	isoDateRe             = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	instantRe             = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3}Z$`)
	invoiceMonthRe        = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])$`)
	integrationProviderRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
	emailRe               = regexp.MustCompile(`^[A-Za-z0-9.!#$%&'*+/=?^_{|}~-]{1,64}@[A-Za-z0-9.-]{1,253}$`)
)

func typed[T any](name string, ok func(T) bool) kind {
	return kind{name: name, check: func(v any) (any, error) {
		t, is := v.(T)
		if !is {
			return nil, fmt.Errorf("a %T isn't a %s", v, name)
		}
		if ok != nil && !ok(t) {
			return nil, fmt.Errorf("%v isn't a valid %s", v, name)
		}
		return t, nil
	}}
}

func matching(name string, re *regexp.Regexp, max int) kind {
	return typed(name, func(s string) bool { return len(s) <= max && re.MatchString(s) })
}

func oneOf(values ...string) kind {
	return typed("one of "+fmt.Sprint(values), func(s string) bool { return slices.Contains(values, s) })
}

func someOf(values ...string) kind {
	k := typed("list of "+fmt.Sprint(values), func(l []string) bool {
		if len(l) > maxDetailList {
			return false
		}
		for _, s := range l {
			if !slices.Contains(values, s) {
				return false
			}
		}
		return true
	})
	return k
}

var (
	boolean = func() kind { k := typed[bool]("boolean", nil); k.boolean = true; return k }()
	number  = kind{name: "number", check: func(v any) (any, error) {
		switch n := v.(type) {
		case int:
			return int64(n), nil
		case int64:
			return n, nil
		}
		return nil, fmt.Errorf("a %T isn't a whole number", v)
	}}
	skillName   = matching("skill name", skillNameRe, 40)
	packID      = matching("pack id", packIDRe, 40)
	tag         = matching("tag", tagRe, 35)
	ssoProvider = matching("provider id", ssoProviderRe, 32)
	host        = matching("host", hostRe, 255)
	email       = matching("email address", emailRe, 254)

	settingName  = matching("setting name", settingNameRe, 40)
	settingValue = matching("setting value", settingValueRe, 32)

	roles             = oneOf("admin", "member")
	spaceRoles        = oneOf("editor", "viewer")
	conversationRoles = oneOf("viewer", "participant")
	modes             = oneOf("own_else_shared", "own", "shared")
	scanModes         = oneOf("off", "warn", "block")
	clis              = oneOf("claude", "codex", "grok")
	terminalKinds     = oneOf("shell", "sign_in")
	terminalEndings   = oneOf("exited", "closed", "idle", "expired", "lost", "off", "lease", "no_grant", "removed", "signed_out", "turned_off",
		"access_lost", "another_account", "server_stopped", "not_started", "unconfirmed", "failed")
	personalCLIs         = oneOf("opencode", "antigravity")
	integrationProviders = matching("integration provider", integrationProviderRe, 32)
	integrationKinds     = oneOf("payments", "files", "messages", "gmail", "calendar")
	dataSourceKinds      = oneOf("storage_usage", "conversations", "ai_usage", "host_metrics")
	integrationModes     = oneOf("test", "live")
	cascadeFlag          = boolean
	skillScopes          = oneOf("user", "space", "workspace")
	currencyCode         = oneOf(currency.Codes()...)
	isoDate              = matching("date", isoDateRe, 10)
	invoiceMonth         = matching("month", invoiceMonthRe, 7)
	legalHoldKinds       = oneOf("space", "audit_range")
	localTerminalEndings = oneOf("exited", "closed", "idle", "expired", "lost", "signed_out", "another_account", "server_stopped", "not_started")
	instant              = matching("time", instantRe, 24)
)

var schemas = map[string]map[string]kind{
	ConnectorAnswersChanged: {"entry": number, "enabled": boolean},
	SharedKeyAdded:          {"entry": number, "members": number},
	SharedKeyRemoved:        {"entry": number, "members": number},
	SharedKeyChanged:        {"entry": number, "members": number},
	NodePairingCreated:      {},
	NodePaired:              {"install": oneOf("user", "protected")},
	NodeRemoved:             {"confirmed": boolean},
	NodeWorkspacesChanged:   {"allowed": boolean},
	NodeWaitCreated:         {},
	NodeWaitCanceled:        {},
	NodeJobStarted:          {},
	NodeJobStopped:          {},
	NodeFolderShared:        {"writable": boolean},
	NodeFolderUnshared:      {},
	NodeModelOn:             {},
	NodeModelOff:            {},
	NodeTerminalChanged:     {"on": boolean},
	NodeTerminalOpened:      {"kind": terminalKinds, "cli": clis},
	NodeTerminalEnded:       {"reason": terminalEndings, "minutes": number},

	LocalTerminalOpened: {},
	LocalTerminalEnded:  {"reason": localTerminalEndings, "minutes": number},

	BrowserLocationChanged: {"on_computer": boolean},
	BrowserRouteChanged:    {"routed": boolean},
	SetupCompleted:         {},
	LoginSucceeded:         {"method": oneOf("password")},
	LoginFailed:            {"method": oneOf("password"), "reason": oneOf("unknown_account", "no_password", "wrong_password", "wrong_code", "account_disabled")},
	Logout:                 {},
	SessionRevoked:         {},
	OtherSessionsRevoked:   {"logins_ended": number},
	AgentBrowserLoginEnded: {"desktop_logins_ended": number, "access_ended": number},
	PasswordChanged:        {},
	PasswordChangeFailed:   {},
	PasswordResetCreated:   {},
	PasswordResetUsed:      {},

	TwoFactorEnabled:               {},
	TwoFactorDisabled:              {},
	TwoFactorRecoveryCodesReplaced: {},
	TwoFactorCleared:               {},
	TwoFactorRequirementChanged:    {"required": boolean},

	PasswordResetRequested: {"emailed": boolean},

	DesktopSignInApproved: {},
	DesktopSignInUsed:     {"method": oneOf("password", "sso")},

	SSOLoginSucceeded: {"provider": tag},
	SSOLoginFailed:    {"provider": tag, "reason": tag},
	SSOIdentityLinked: {"provider": tag, "created_account": boolean},

	WorkspaceCreated:  {"allowed_by": oneOf("admins", "anyone")},
	WorkspaceUpdated:  {"fields": someOf("name", "locale", "public_links", "nodes", "public_form_daily_cap"), "locale": tag, "enabled": boolean, "allowed": boolean, "cap": number},
	InviteCreated:     {"email": email, "role": roles, "org_admin": boolean},
	InviteRevoked:     {"email": email, "role": roles, "org_admin": boolean, "cascade": cascadeFlag},
	InviteEmailed:     {},
	InviteAccepted:    {"role": roles, "already_member": boolean},
	MemberRoleChanged: {"from": roles, "to": roles, "org_admin": boolean},
	MemberRemoved:     {"role": roles, "org_admin": boolean},
	MemberDisabled:    {"logins_ended": number},
	MemberEnabled:     {},

	AccountDeletionRequested: {"purge_days": number, "logins_ended": number},
	AccountDeletionCancelled: {},
	AccountPurged: {
		"private_spaces": number, "conversations": number, "access_grants": number,
		"cli_accounts": number, "push_subscriptions": number, "documents_anonymized": number,
		"mentions_anonymized": number, "uploads_removed": number, "cleanups_pending": number,
		"held_spaces_rewritten": number,
	},

	AssistantRequestDecided:      {"accepted": boolean, "request_id": number, "action": oneOf("activate_routine", "run_routine", "delete_routine", "switch_cli_account"), "routine_id": number, "conversations": number, "attachments": number, "cli": oneOf("claude", "codex", "grok"), "account_chosen": boolean},
	AssistantConversationManaged: {"action": oneOf("open_conversations", "rename_conversation", "conclude_conversation", "answer_question"), "conversations": number},
	AccessTokenCreated:           {"expires": boolean, "read_conversations": boolean, "audit_read": boolean, "file_tools": boolean, "app_control": boolean, "open": oneOf("blocked", "ask", "automatic"), "files": boolean, "routines": boolean, "change": boolean, "shared": boolean, "skills": boolean, "questions": boolean, "turn_files": boolean, "attach": boolean, "cli": oneOf("off", "ask"), "propose_accounts": boolean, "waiting": boolean, "load": boolean, "write_docs": boolean, "boards": boolean, "apps": boolean},
	AccessTokenScopeChanged:      {"read_conversations": boolean, "file_tools": boolean, "app_control": boolean, "open": oneOf("blocked", "ask", "automatic"), "files": boolean, "routines": boolean, "change": boolean, "shared": boolean, "skills": boolean, "questions": boolean, "turn_files": boolean, "attach": boolean, "cli": oneOf("off", "ask"), "propose_accounts": boolean, "waiting": boolean, "load": boolean, "write_docs": boolean, "boards": boolean, "apps": boolean},
	AccessTokenRevoked:           {"cascade": cascadeFlag},
	AccessTokenUsed:              {},
	AuditExported:                {"events": number, "first_at": instant, "last_at": instant, "more": boolean, "via": oneOf("session", "token")},

	SpaceCreated:           {},
	SpaceUpdated:           {"fields": someOf("name", "archived", "offline_downloads"), "archived": boolean, "offline_downloads": boolean},
	SpaceMemberAdded:       {"user_id": number, "role": spaceRoles},
	SpaceMemberRoleChanged: {"user_id": number, "from": spaceRoles, "to": spaceRoles},
	SpaceMemberRemoved:     {"user_id": number, "role": spaceRoles, "cascade": cascadeFlag},

	DocumentVersionsRemoved: {"versions": number, "freed_bytes": number},
	RecordFieldErased:       {"collection_id": number, "app": boolean},

	AgentPrivateSet:     agentPrivateDetails,
	AgentPrivateCleared: agentPrivateDetails,

	ConversationPublished:      {},
	ConversationRepublished:    {},
	ConversationWithdrawn:      {},
	ConversationShared:         {"user_id": number, "role": conversationRoles},
	ConversationShareChanged:   {"user_id": number, "role": conversationRoles},
	ConversationUnshared:       {"user_id": number},
	ChildAccountChosen:         {"delegation": number},
	ChildAccountWithdrawn:      {"delegation": number},
	ConversationTrashed:        {},
	ConversationRestored:       {},
	ConversationHeldPartsShown: {},

	ConversationPermissionsChanged:  {"permissions": oneOf("allow_all", "ask")},
	ChatDefaultPermissionChanged:    {"permissions": oneOf("allow_all", "ask")},
	ConversationAccountToolsChanged: {"enabled": boolean},
	MemorySwitched:                  {"on": boolean},
	MemoryNoteSaved:                 {},
	MemoryNoteChanged:               {},
	MemoryNotesRemoved:              {"notes": number},
	ChatDefaultsChanged:             {"fields": someOf("agent", "model", "effort")},

	ServerUpdateRequested: {"channel": oneOf("release", "main")},
	GalleryReviewed:       {"submission": number, "decision": oneOf("approved", "refused")},
	GallerySkillSubmitted: {"submission": number},
	AppGalleryRefreshed:   {"sequence": number},

	ServerSettingChanged: {"setting": settingName, "sealed": boolean, "from": settingValue, "to": settingValue, "widened": boolean},
	ServerRestarted:      {},
	SessionPolicyChanged: {"setting": oneOf("session_lifetime", "session_idle_timeout"), "from": settingValue, "to": settingValue},
	SSOProviderSaved:     {"provider": ssoProvider, "created": boolean, "secret_replaced": boolean},
	SSOProviderRemoved:   {"provider": ssoProvider},

	ManagedBrokerAccessSet:     {},
	ManagedBrokerAccessCleared: {},

	SCIMTokenCreated: {},
	SCIMTokenRotated: {},
	SCIMTokenRevoked: {},

	SCIMUserCreated: {},
	SCIMUserUpdated: {"fields": someOf("name", "email")},
	SCIMUserRemoved: {"account_disabled": boolean, "logins_ended": number, "manual_spaces_removed": number},
	SCIMUserAdopted: {},
	SCIMUserEnabled: {},
	SCIMSyncRefused: {"reason": oneOf("last_admin")},

	SCIMGroupCreated: {"members": number},
	SCIMGroupChanged: {"fields": someOf("name", "externalId", "members"), "members_added": number, "members_removed": number},
	SCIMGroupRemoved: {"members": number},
	SCIMGroupMapped:  {"kind": oneOf("role", "space"), "mapping": oneOf("set", "removed")},
	SCIMGroupApplied: {"added": number, "changed": number, "removed": number, "role_granted": number, "role_withdrawn": number, "skipped_manual": number},

	DirectoryConnected:    {"provider": oneOf("google"), "replaced": boolean},
	DirectoryDisconnected: {"provider": oneOf("google")},

	AllDataExportStarted:   {},
	DataExportStarted:      {},
	WorkspaceExportStarted: {"spaces": number},

	ProviderAccountCreated: {"kind": oneOf("openai-compatible"), "scope": oneOf("workspace", "user"), "base_host": host, "api_key_set": boolean},
	ProviderAccountUpdated: {
		"kind": oneOf("openai-compatible"), "scope": oneOf("workspace", "user"), "base_host": host, "api_key_changed": boolean,
		"fields": someOf("display_name", "base_url", "api_key", "compat", "models"),
	},
	ProviderAccountRemoved:  {"kind": oneOf("openai-compatible"), "scope": oneOf("workspace", "user")},
	SharedCLIAccountCreated: {"cli": clis, "base_host": host, "api_key_set": boolean},
	SharedCLIAccountUpdated: {
		"cli": clis, "base_host": host, "api_key_changed": boolean, "fields": someOf("label", "base_url", "model", "api_key"),
	},
	SharedCLIAccountRemoved:   {"cli": clis, "members_signed_out": number},
	CLIModesChanged:           {"default_mode": modes, "members_changed": number},
	CLIAccountSignInStarted:   {"cli": oneOf("claude", "codex", "grok", "antigravity"), "slot": number, "node": boolean},
	CLIAccountConnected:       {"cli": personalCLIs, "slot": number},
	CLIAccountDisconnected:    {"cli": personalCLIs, "slot": number},
	CLIAccountLocationChanged: {"cli": clis, "slot": number, "node": boolean},
	CLIAccountOrderChanged:    {"fields": someOf("enabled", "wait_for_limit", "accounts")},
	SearchEmbeddingsChanged:   {"enabled": boolean, "account": number, "cascade": cascadeFlag},
	SearchConsentChanged:      {"enabled": boolean, "cascade": cascadeFlag},
	DictationSettingsChanged: {
		"engine": tag, "language": tag, "base_host": host, "api_key_changed": boolean, "api_key_set": boolean,
		"notice_confirmed": boolean,
	},
	SpeechSettingsChanged: {"engine": tag, "base_host": host, "api_key_changed": boolean, "api_key_set": boolean},

	IntegrationCreated: {
		"provider": integrationProviders, "kind": integrationKinds, "mode": integrationModes,
		"api_key_set": boolean, "webhook_secret_set": boolean, "client_secret_set": boolean,
	},
	IntegrationUpdated: {
		"provider": integrationProviders, "mode": integrationModes,
		"fields":          someOf("display_name", "settings", "max_amount", "currencies", "api_key", "webhook_secret", "client_secret", "provider_secret", "password"),
		"api_key_changed": boolean, "webhook_secret_changed": boolean, "client_secret_changed": boolean,
		"connections_removed": number,
	},
	IntegrationRemoved:           {"provider": integrationProviders, "kind": integrationKinds},
	IntegrationDisabled:          {"provider": integrationProviders},
	IntegrationEnabled:           {"provider": integrationProviders},
	IntegrationSpacesChanged:     {"provider": integrationProviders, "added": number, "removed": number},
	IntegrationSpacesKept:        {"provider": integrationProviders, "kept": number},
	IntegrationNewLinkAllowed:    {"provider": integrationProviders, "app_id": number, "effect_id": number},
	IntegrationConnectionRemoved: {"provider": integrationProviders, "integration_id": number},
	IntegrationConnectionCreated: {"provider": integrationProviders, "integration_id": number},
	IntegrationEventRetried:      {"provider": integrationProviders, "event_id": number},

	AppIntegrationRequested: {"kind": integrationKinds, "app_id": number},
	AppIntegrationApproved: {
		"kind": integrationKinds, "app_id": number, "integration_id": number, "provider": integrationProviders,
		"space_allowed": boolean,
	},
	AppIntegrationRejected: {"kind": integrationKinds, "app_id": number},
	AppIntegrationRevoked:  {"kind": integrationKinds, "app_id": number, "integration_id": number},

	AppDataSourceRequested: {"kind": dataSourceKinds, "app_id": number},
	AppDataSourceApproved:  {"kind": dataSourceKinds, "app_id": number},
	AppDataSourceRejected:  {"kind": dataSourceKinds, "app_id": number},
	AppDataSourceRevoked:   {"kind": dataSourceKinds, "app_id": number},

	AppAgentConsentGranted: {"app_id": number},
	AppAgentConsentRevoked: {"app_id": number},

	AgentProfileCreated: {"scope": skillScopes, "name": skillName},
	AgentProfileUpdated: {"scope": skillScopes, "name": skillName, "fields": someOf("name", "title", "icon", "description", "instructions", "skills_mode", "skill_ids", "enabled")},
	AgentProfileRemoved: {"scope": skillScopes, "name": skillName},

	SkillCreated:         {"scope": skillScopes, "space_id": number, "name": skillName, "origin_gallery": boolean},
	SkillUpdated:         {"scope": skillScopes, "space_id": number, "name": skillName, "fields": someOf("name", "title", "description", "body", "enabled")},
	SkillRemoved:         {"scope": skillScopes, "space_id": number, "name": skillName},
	FolderSkillAllowed:   {},
	FolderSkillWithdrawn: {},

	PublicationAccessChanged: {"domain_connected": boolean, "automatic": boolean, "indexable": boolean, "member_access": boolean, "access": oneOf("public", "password", "team"), "password_changed": boolean},
	PublicationCreated:       publicationDetails,
	PublicationUpdated:       publicationDetails,
	PublicationRevoked:       publicationDetails,

	CollectionLinkCreated: {"space_id": number, "app": boolean},
	CollectionLinkRevoked: {"space_id": number, "app": boolean},

	PersonalKeySaved:   {},
	PersonalKeyDeleted: {},

	RoutineCreated:        {},
	RoutineUpdated:        {"fields": someOf("title", "prompt", "precheck", "schedule", "model", "notify", "paused"), "paused": boolean},
	RoutineRemoved:        {},
	RoutineCodingAccepted: {"version": number},
	RoutineRunContinued:   {"run": number, "attempt": number},
	RoutineAdminSet:       {"user_id": number, "enabled": boolean},

	UsagePricesChanged:  {"version": number, "currency": currencyCode, "models": number, "effective_from": isoDate},
	UsageBudgetChanged:  {"workspace_default": boolean, "currency": currencyCode, "cleared": boolean, "unlimited": boolean},
	UsageInvoiceChanged: {"month": invoiceMonth, "currency": currencyCode, "cleared": boolean},

	AdoptionSettingsChanged: {"min_group_size": number},
	AdoptionReportViewed:    {"days": number},
	AdoptionReportExported:  {"format": oneOf("json", "csv"), "days": number},

	LegalHoldPlaced:   {"kind": legalHoldKinds},
	LegalHoldReleased: {"kind": legalHoldKinds, "audit_events": number, "deleted_records": number, "history_rows": number, "publication_copies": number},

	SpaceRetentionChanged: {"keep_days": number, "cleared": boolean, "server_shortened": boolean},

	AuditRetentionChanged: {"keep_days": number, "cleared": boolean, "server_shortened": boolean},

	SpaceDeletionRequested: {"purge_days": number},
	SpaceDeletionCancelled: {},
	SpaceDeleted: {"boards": number, "apps": number, "collections": number, "skills": number, "pins": number,
		"publications": number, "whiteboards": number, "members": number},

	RemovalsReplayed:          {"members_removed": number, "space_members_removed": number, "accounts_disabled": number, "deletions_requested": number, "deletions_delayed": number},
	RestoreWithoutRemovalsLog: {"reason": oneOf("removals_log_missing", "removals_log_invalid", "removals_log_too_short", "removals_log_other_installation"), "deletions_delayed": number},
	AdminGrantedByHost:        {"new_member": boolean},
	RoutinesPausedByRestore:   {"routines": number},
	StarterPackApplied:        {"pack": packID, "pack_version": number, "locale": oneOf("en", "pt-BR"), "created": number, "applied_before": number, "skipped": number, "refused": number},

	WorkspaceDeletionRequested: {},
	WorkspaceDeletionCancelled: {},
	WorkspacePurged:            {"members": number, "invites": number, "conversations": number, "integrations": number, "audit_events": number},

	CLIWorkerTurnsGone: {"turns": number, "workspaces": number},

	UploadScanChanged: {"from": scanModes, "to": scanModes},

	UsageGroupBudgetChanged: {"currency": currencyCode, "cleared": boolean},

	OrganizationCreated:          {},
	OrganizationWorkspaceAdded:   {},
	OrganizationWorkspaceRemoved: {},
	OrganizationAdminGranted:     {},
	OrganizationAdminRemoved:     {},
	OrganizationDefaultsChanged: {
		"fields":                  someOf("storage_quota_workspace", "storage_quota_user", "workspace_creation"),
		"storage_quota_workspace": number, "storage_quota_user": number,
		"workspace_creation": oneOf("anyone", "admins", "off"),
	},

	AgentPolicyChanged: {
		"version": number, "fields": someOf("denied_classes", "approval_classes", "allowed_models", "deny_personal_providers", "deny_personal_cli_logins", "allow_all", "denied_spaces"),
		"denied_classes": someOf("read", "write", "destructive", "external", "browser", "computer"), "allowed_models": number, "denied_spaces": number,
		"deny_personal_providers": boolean, "deny_personal_cli_logins": boolean, "allow_all": oneOf("owner_may", "never"),
	},
	AgentPolicyGroupChanged:    {"models": number, "cleared": boolean},
	AgentActivityViewed:        {"days": number},
	AgentActivityByNameChanged: {"by_name": boolean, "members_told": boolean},
	OffboardingReportViewed:    {},
	AgentToolApprovalAnswered: {
		"class":    oneOf("write", "destructive", "external", "browser", "computer"),
		"tool":     matching("tool name", toolNameRe, 64),
		"decision": oneOf("allow", "deny"),
	},
}

var agentPrivateDetails = map[string]kind{
	"space_id": number,
	"folder":   boolean,
}

var publicationDetails = map[string]kind{
	"automatic": boolean, "indexable": boolean, "member_access": boolean,
	"kind":     oneOf("document", "app_form"),
	"access":   oneOf("public", "password", "team"),
	"space_id": number,
}
