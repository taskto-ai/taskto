package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/adoption"
	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentprivate"
	"taskto.ai/taskto/internal/agentprofiles"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apitypes"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/appwindows"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auditretention"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/checklist"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/datasource"
	"taskto.ai/taskto/internal/desk"
	"taskto.ai/taskto/internal/dictation"
	"taskto.ai/taskto/internal/directory"
	"taskto.ai/taskto/internal/doccomments"
	"taskto.ai/taskto/internal/docpins"
	"taskto.ai/taskto/internal/export"
	"taskto.ai/taskto/internal/gallery"
	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/legalholds"
	"taskto.ai/taskto/internal/linkpreview"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/loadstats"
	"taskto.ai/taskto/internal/localterm"
	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/managedcred"
	"taskto.ai/taskto/internal/mcpserver"
	"taskto.ai/taskto/internal/memory"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/offboarding"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/publish"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/readiness"
	"taskto.ai/taskto/internal/recordstore"
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/scim"
	"taskto.ai/taskto/internal/scimgroups"
	"taskto.ai/taskto/internal/search"
	"taskto.ai/taskto/internal/secretscan"
	"taskto.ai/taskto/internal/serversettings"
	"taskto.ai/taskto/internal/skills"
	"taskto.ai/taskto/internal/spacedeletion"
	"taskto.ai/taskto/internal/spaceretention"
	"taskto.ai/taskto/internal/speech"
	"taskto.ai/taskto/internal/starterpacks"
	"taskto.ai/taskto/internal/uploadscan"
	"taskto.ai/taskto/internal/usageinvoices"
	"taskto.ai/taskto/internal/usageprices"
	"taskto.ai/taskto/internal/vault"
	"taskto.ai/taskto/internal/waiting"
	"taskto.ai/taskto/internal/webui"
	"taskto.ai/taskto/internal/whiteboard"
	"taskto.ai/taskto/internal/workspacedeletion"
	"taskto.ai/taskto/internal/workspacedirectory"
)

type Options struct {
	SpaceDeleteGrace  time.Duration
	WebUI             fs.FS
	Auth              auth.Options
	AgentState        func() string
	AgentOffNext      func() bool
	Ready             *readiness.Tracker
	DataDir           string
	Knowledge         knowledge.Options
	Providers         *providers.Service
	Search            *search.Index
	Conversations     *conversations.Service
	Live              *live.Hub
	Whiteboard        whiteboard.Options
	WhiteboardsReady  func(*whiteboard.Service)
	Tools             *agenttools.Service
	CLIAccounts       *cliaccounts.Service
	Dictation         *dictation.Service
	Speech            *speech.Service
	Integrations      *integrations.Service
	Gallery           *gallery.Service
	ManagedCredential *managedcred.Store
	ServerSettings    *serversettings.Service
	Browser           *agentbrowser.Service
	Nodes             *nodes.Service
	LocalTerminals    *localterm.Service
	Notifications     *notifications.Service
	Routines          *routines.Service
	Activity          *agentactivity.Service
	Records           *recordstore.Service
	Quota             *quota.Service
	HostMetrics       *hostmetrics.Sampler
	Scheduler         *schedule.Service
	Mail              *mail.Service
	LinkPreview       *linkpreview.Service
	PublishReady      func(*publish.Service)
	PublishClock      func() time.Time
	SCIMClock         func() time.Time
	Directory         *directory.Service
	MailTestCooldown  time.Duration
	MailTestClock     func() time.Time
	AccountsReady     func(*auth.Service)
	AppsReady         func(*apps.Service)
	Export            export.Options
	BackupDataDir     string
	UpdateStatusDir   string
	UpdateRequestDir  string
	CapacityReportDir string
	CapacityOwner     uint32
	RestoreDrillDir   string
	CapacityClock     func() time.Time
	Load              *loadstats.Stats
}

func New(version string, sqlDB *sql.DB, opts Options) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", healthz(version, sqlDB, opts.AgentState, opts.AgentOffNext, opts.Ready))
	mux.Handle("GET /healthz/ready", readyz(opts.Ready))
	mux.Handle("GET /healthz/backup", backupHealth(opts.BackupDataDir))
	opts.Auth.Mail = opts.Mail
	opts.Auth.Computers = opts.Nodes != nil
	accounts := auth.New(sqlDB, opts.Auth)
	if opts.AccountsReady != nil {
		opts.AccountsReady(accounts)
	}
	accounts.OnSignInFound(notifications.NoteFoundSignIn)
	accounts.Routes(mux)
	if err := releaseRoutes(mux, accounts, sqlDB, version, packagedRelease); err != nil {
		return nil, err
	}
	mux.Handle("GET /api/workspaces/{workspace}/backup", accounts.RequireOperator(backupStatus(opts.BackupDataDir)))
	mux.Handle("GET /api/workspaces/{workspace}/updates", accounts.RequireOperator(updateStatus(version, opts.UpdateStatusDir, opts.UpdateRequestDir)))
	mux.Handle("POST /api/workspaces/{workspace}/updates/request", accounts.RequireOperator(updateRequest(version, opts.UpdateStatusDir, opts.UpdateRequestDir, sqlDB, time.Now)))
	hostChecklistRoutes(mux, accounts, sqlDB)
	capacityRoutes(mux, accounts, opts)
	load := opts.Load
	if load == nil {
		load = loadstats.New(nil)
	}
	load.Routes(mux, accounts)
	if opts.Tools != nil {
		opts.Tools.SetLoad(load)
	}
	workspacedirectory.New(sqlDB).Routes(mux, accounts)
	auditRoutes(mux, accounts, sqlDB)
	adoptionRoutes(mux, accounts, adoption.New(sqlDB))
	mux.Handle("GET /api/workspaces/{workspace}/diagnostics", accounts.RequireOperator(diagnostics(sqlDB, opts.BackupDataDir, opts.AgentState)))
	if opts.ServerSettings != nil {
		serversettings.Routes(mux, accounts, opts.ServerSettings)
	}
	mailRoutes(mux, accounts, opts.Mail, newMailTestGate(opts.MailTestCooldown, orNow(opts.MailTestClock)))
	linkPreviewRoutesOn(mux, accounts, orLinkPreview(opts.LinkPreview), time.Now)
	var modelReach func(context.Context, int64, int64) (providers.Reach, error)
	if opts.Providers != nil {
		modelReach = opts.Providers.Reach
	}
	checklist.New(sqlDB, checklist.Options{
		Models: modelReach,
		Email:  opts.Mail.Configured,
		Backups: func() (bool, error) {
			_, ok, err := readBackupStatus(opts.BackupDataDir)
			return ok, err
		},
	}).Routes(mux, accounts)
	prices := usageprices.New(sqlDB)
	prices.Routes(mux, accounts)
	budgets.New(sqlDB, prices).Routes(mux, accounts)
	usageinvoices.New(sqlDB, prices).Routes(mux, accounts)
	serverKeep := retention.Fixed(apps.DefaultDeletedRetention)
	auditKeep := retention.Fixed(audit.DefaultRetention)
	if opts.ServerSettings != nil {
		serverKeep = opts.ServerSettings.Policy("app_deleted_retention")
		auditKeep = opts.ServerSettings.Policy("audit_retention")
	}
	holds := legalholds.New(sqlDB, legalholds.Sweeps{Key: opts.Auth.Key, Audit: auditKeep, Apps: serverKeep})
	holds.Routes(mux, accounts)
	if opts.Auth.Key != nil {
		spaceretention.New(sqlDB, opts.Auth.Key, serverKeep).Routes(mux, accounts)
		auditretention.New(sqlDB, opts.Auth.Key, auditKeep).Routes(mux, accounts)
	}
	desks := desk.New(sqlDB)
	desks.Routes(mux, accounts)
	spaces := access.New(sqlDB, accounts)
	activity := opts.Activity
	if activity == nil {
		activity = agentactivity.New(sqlDB)
	}
	policy := agentpolicy.New(sqlDB).WithRecorder(activity)
	policy.Routes(mux, accounts, spaces)
	activity.Routes(mux, accounts)
	offboarding.New(sqlDB, spaces).Routes(mux, accounts)
	memory.New(sqlDB).Routes(mux, accounts)
	spaces.Routes(mux)
	spacedeletion.New(sqlDB, spaces, opts.SpaceDeleteGrace).Routes(mux, accounts)
	workspaceDeletion := workspacedeletion.New(sqlDB, opts.SpaceDeleteGrace)
	if opts.Live != nil {
		workspaceDeletion.OnSuspended(opts.Live.EndSpace)
	}
	if opts.Conversations != nil {
		workspaceDeletion.OnSuspendedWorkspace(opts.Conversations.EndWorkspaceStreams)
		spaces.OnMemberRemoved(opts.Conversations.LeftSpace)
	}
	workspaceDeletion.Routes(mux, accounts)
	if opts.Live != nil {
		opts.Live.UseSessions(accounts.WatchSession)
		spaces.OnMemberRemoved(opts.Live.EndUserIn)
	}
	boardSvc := boards.New(sqlDB, spaces)
	if opts.Scheduler != nil {
		boardSvc.WithScheduler(opts.Scheduler)
		spaces.OnArchiveChange(boardSvc.SyncSpace)
		spaces.OnMemberAdded(boardSvc.SyncSpaceMember)
		accounts.OnMemberAdded(boardSvc.SyncWorkspaceMember)
		accounts.OnTimeZoneChanged(boardSvc.SyncTimeZone)
	}
	if opts.Notifications != nil {
		accounts.OnTimeZoneChanged(opts.Notifications.SyncTimeZone)
		accounts.OnExplicitTimeZoneChanged(opts.Notifications.FollowProfileTimeZone)
	}
	boardSvc.Routes(mux)
	var kb *knowledge.Store
	if opts.Search != nil {
		kb = opts.Search.Knowledge()
		kb.Routes(mux, spaces)
		opts.Search.Routes(mux, accounts, spaces)
	} else if opts.DataDir != "" {
		kb = knowledge.New(opts.DataDir, opts.Knowledge)
		kb.Routes(mux, spaces)
	}
	var boardFiles export.Whiteboards
	if kb != nil && opts.Live != nil {
		opts.Whiteboard.DataDir, opts.Whiteboard.Quota = opts.DataDir, opts.Quota
		whiteboards := whiteboard.New(sqlDB, kb, opts.Live, spaces, opts.Whiteboard)
		whiteboards.Routes(mux, spaces)
		boardFiles = whiteboards
		if opts.WhiteboardsReady != nil {
			opts.WhiteboardsReady(whiteboards)
		}
	}
	platform := apps.Platform{Boards: boardSvc, ProviderKinds: providerKinds, Sources: datasource.For(datasource.Services{Quota: opts.Quota, Conversations: opts.Conversations, AIUsage: opts.CLIAccounts.AIUsageSource()}).WithHost(opts.HostMetrics.Source(), auth.OperatorCheck(sqlDB))}
	if opts.Integrations != nil {
		platform = platform.WithIntegrations(opts.Integrations)
	}
	appsService := apps.New(sqlDB, spaces).WithFiles(opts.DataDir).WithPlatform(platform).WithGallery(opts.Gallery)
	appsService.SetPolicy(policy)
	if opts.Scheduler != nil {
		appsService.WithScheduler(opts.Scheduler)
	}
	if kb != nil {
		appsService.WithSpaceHolder(kb)
	}
	if opts.Quota != nil {
		appsService.WithQuota(opts.Quota)
		opts.Quota.Routes(mux, accounts)
	}
	if opts.Scheduler != nil {
		spaces.OnArchiveChange(appsService.SyncSpaceReminders)
		spaces.OnMemberAdded(appsService.SyncSpaceMemberReminders)
		accounts.OnMemberAdded(appsService.SyncWorkspaceMemberReminders)
		accounts.OnTimeZoneChanged(appsService.SyncUserReminders)
		accounts.OnMemberEnabled(appsService.RequestUserReminderResync)
		spaces.OnAppGrantsChanged(appsService.RequestAppReminderResync)
	}
	if opts.Notifications != nil {
		opts.Notifications.WithReminderSource(appsService)
		opts.Notifications.WithEffectSource(appsService)
	}
	appsService.Routes(mux)
	appsService.ApprovalRoutes(mux, accounts)
	appsService.DataSourceRoutes(mux, accounts)
	appsService.HomeRoutes(mux, accounts)
	appsService.TemplateRoutes(mux, accounts)
	gallery.Routes(mux, accounts, opts.Gallery)
	if opts.ManagedCredential != nil {
		managedcred.Routes(mux, accounts, opts.ManagedCredential)
	}
	if opts.Auth.Key != nil {
		groups := scimgroups.New(sqlDB, accounts, spaces)
		accounts.OnDirectoryActivated(groups.ReconcileActivated)
		provisioning := scim.New(scim.NewStore(sqlDB, opts.Auth.Key), scim.Options{Now: opts.SCIMClock, Directory: accounts, Groups: groups})
		groups.Routes(mux, accounts)
		provisioning.AdminRoutes(mux, accounts)
		provisioning.Routes(mux)
	}
	if opts.Directory != nil {
		opts.Directory.Routes(mux, accounts)
	}
	if opts.AppsReady != nil {
		opts.AppsReady(appsService)
	}
	if opts.Notifications != nil {
		opts.Notifications.Routes(mux, accounts)
	}
	profiles := agentprofiles.New(sqlDB, spaces)
	profiles.Routes(mux, accounts)
	skillStore := skills.New(sqlDB, spaces).WithKnowledge(kb)
	if opts.Conversations != nil {
		skillStore.SetConversationSelection(opts.Conversations.SelectedSkills)
	}
	var connectors *vault.Connectors
	if opts.Tools != nil {
		connectors = opts.Tools.Connectors
	}
	vault.Routes(mux, accounts, sqlDB, opts.Auth.Key, connectors)
	skillStore.Routes(mux, accounts, spaces)
	skillStore.ReviewRoutes(mux, accounts, opts.Auth.Key)
	gallery.SkillRoutes(mux, accounts, spaces, skillStore, opts.Gallery)
	if kb != nil {
		var packQuota starterpacks.Quota
		if opts.Quota != nil {
			packQuota = opts.Quota
		}
		packs := starterpacks.NewService(sqlDB, spaces, kb, packQuota, boardSvc).WithSkills(skillStore).WithApps(appsService)
		mountStarterPacks(mux, accounts, packs, time.Now)
	}
	records := opts.Records
	if records == nil {
		records = recordstore.New(sqlDB, spaces).WithQuota(opts.Quota)
	}
	export.New(sqlDB, spaces, kb, boardSvc, appsService, opts.Conversations, desks, opts.Export).
		WithSkills(skillStore).WithAgentProfiles(profiles).WithRecords(records).WithWhiteboards(boardFiles).Routes(mux, accounts)
	records.Routes(mux)
	if opts.Routines != nil {
		opts.Routines.Routes(mux, accounts)
	}
	if opts.Providers != nil {
		opts.Providers.Routes(mux, accounts)
	}
	if opts.Conversations != nil {
		opts.Conversations.Routes(mux, accounts)
	}
	waiting.New(waitingSources(opts)...).Routes(mux, accounts)
	if opts.CLIAccounts != nil {
		policy.OnSaved(opts.CLIAccounts.PolicySaved)
		opts.CLIAccounts.Routes(mux, accounts)
		opts.CLIAccounts.SharedRoutes(mux, accounts)
		opts.CLIAccounts.OperatorRoutes(mux, accounts)
		opts.CLIAccounts.SwitchingRoutes(mux, accounts)
	}
	if opts.Dictation != nil {
		opts.Dictation.Routes(mux, accounts, spaces)
	}
	if opts.Speech != nil {
		opts.Speech.Routes(mux, accounts)
	}
	if opts.Integrations != nil {
		if opts.Conversations != nil {
			opts.Integrations.SetChatSender(opts.Conversations)
		}
		opts.Integrations.SetFileCounter(activity)
		opts.Integrations.Routes(mux, accounts, spaces)
		opts.Integrations.HookRoutes(mux)
	}
	if opts.Browser != nil {
		opts.Browser.Routes(mux, accounts)
	}
	opts.LocalTerminals.Routes(mux, accounts)
	if opts.Nodes != nil {
		if !opts.Nodes.UsesDB(sqlDB) {
			return nil, errors.New("nodes service uses another database")
		}
		opts.Nodes.Routes(mux, accounts)
	}
	if opts.Tools != nil {
		accounts.AssistantRoutes(mux)
		opts.Tools.Requests.Routes(mux, accounts, sqlDB, opts.Auth.Key)
		mux.Handle(mcpserver.Path, mcpserver.New(version, accounts, opts.Tools))
	}

	mux.Handle("/api/", http.NotFoundHandler())
	mux.Handle("/api", http.NotFoundHandler())

	webFS := opts.WebUI
	if webFS == nil {
		webFS, _ = webui.FS()
	}
	var brand func(context.Context) (webui.Brand, error)
	if opts.ServerSettings != nil {
		brand = func(ctx context.Context) (webui.Brand, error) {
			b, err := opts.ServerSettings.Branding(ctx)
			return webui.Brand(b), err
		}
	}
	web, err := webui.Branded(webFS, brand)
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /oauth/authorize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		web.ServeHTTP(w, r)
	}))
	mux.Handle("/", web)
	if kb != nil {
		kb.SetAudit(sqlDB)
		kb.SetLegalHold(func(sp access.Space) (bool, error) {
			return holds.SpaceInForce(context.Background(), sp.ID, sp.Generation)
		})
		uploadScan := uploadscan.New(sqlDB)
		kb.SetUploadScan(func(ctx context.Context, sp access.Space) (secretscan.Mode, error) {
			return uploadScan.Mode(ctx, sp.WorkspaceID)
		})
		uploadScan.Routes(mux, accounts)
		if opts.Tools != nil {
			control := agenttools.AppControl{Accounts: accounts, UploadScan: uploadScan, PublicURL: opts.Auth.PublicURL}
			if opts.Conversations != nil {
				control.Chats = opts.Conversations
			}
			if opts.Live != nil {
				windows := appwindows.New(opts.Live, accounts)
				windows.Routes(mux)
				control.Windows = windows
			}
			opts.Tools.SetAppControl(control)
		}
		private := agentprivate.New(sqlDB, spaces)
		kb.SetPathMarks(private)
		private.Routes(mux, spaces)
	}
	routes := loadstats.Layer(loadstats.Account, func(next http.Handler) http.Handler {
		return expectAccount(spaces, next)
	}, loadstats.Router(mux))
	if kb != nil && opts.Auth.Key != nil {
		published := publish.New(sqlDB, spaces, kb, opts.Auth.Key, opts.Auth.PublicURL).WithForms(appsService).WithRecords(records)
		if opts.PublishClock != nil {
			published.WithClock(opts.PublishClock)
		}
		published.Routes(mux, accounts, spaces, web)
		routes = loadstats.Layer(loadstats.Gateway, func(next http.Handler) http.Handler {
			return published.Gateway(next, web)
		}, routes)
		if opts.PublishReady != nil {
			opts.PublishReady(published)
		}
		if opts.Conversations != nil {
			published.ChatRoutes(mux, accounts, opts.Conversations)
		}
	}

	if kb != nil {
		kb.SetRemovalLog(publish.RemovalLog(sqlDB))
		kb.SetRemovalBatch(publish.RemovalBatch(sqlDB))
		doccomments.New(sqlDB, spaces, kb).Routes(mux)
		pins := docpins.New(sqlDB, spaces, kb)
		kb.SetDocumentIdentity(pins.Identity)
		pins.Routes(mux)
	}

	rawBody := slices.Concat(knowledge.RawBodyRoutes, apps.RawBodyRoutes, whiteboard.RawBodyRoutes, auth.RawBodyRoutes)
	guarded := loadstats.Layer(loadstats.CSRF, func(next http.Handler) http.Handler {
		return auth.CSRF(next, rawBody...)
	}, routes)
	return load.Handler(busyRetry(versionHeader(version, accounts.ClientAddr(guarded)))), nil
}

const versionHeaderName = "X-Taskto-Version"

func versionHeader(version string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set(versionHeaderName, version)
		}
		next.ServeHTTP(w, r)
	})
}

func expectAccount(spaces *access.Checker, next http.Handler) http.Handler {
	expect := spaces.ExpectUser(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/")) && access.NamesAnAccountOrLogin(r) {
			expect.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func healthz(version string, sqlDB *sql.DB, agentState func() string, agentOffNext func() bool, tracker *readiness.Tracker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		status, database, code := "ok", "ok", http.StatusOK
		if err := sqlDB.PingContext(ctx); err != nil {
			slog.Warn("healthz: database unreachable", "err", err)
			status, database, code = "unavailable", "unreachable", http.StatusServiceUnavailable
		}
		agent := "off"
		if agentState != nil {
			agent = agentState()
		}
		afterRestart := ""
		if agent != "off" && agentOffNext != nil && agentOffNext() {
			afterRestart = "off"
		}
		ready := readinessReply(tracker)
		ready.Ready = ready.Ready && code == http.StatusOK
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(apitypes.Health{
			Status: status, Version: version, Database: database, Agent: agent, AgentAfterRestart: afterRestart,
			Ready: ready.Ready, Warming: ready.Warming, Failed: ready.Failed,
		})
	})
}

func readyz(tracker *readiness.Tracker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := readinessReply(tracker)
		code := http.StatusOK
		if !reply.Ready {
			code = http.StatusServiceUnavailable
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(reply)
	})
}

func readinessReply(tracker *readiness.Tracker) apitypes.Readiness {
	st := tracker.Status()
	reply := apitypes.Readiness{Ready: st.Ready, Warming: []string{}, Failed: []string{}}
	for _, task := range st.Warming {
		reply.Warming = append(reply.Warming, string(task))
	}
	for _, task := range st.Failed {
		reply.Failed = append(reply.Failed, string(task))
	}
	return reply
}

func providerKinds(provider string) []string {
	if p := integrations.Lookup(provider); p != nil {
		return p.Kinds()
	}
	return nil
}

func orNow(clock func() time.Time) func() time.Time {
	if clock == nil {
		return time.Now
	}
	return clock
}
