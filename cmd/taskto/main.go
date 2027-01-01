package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	_ "time/tzdata"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/accountdeletion"
	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/datasource"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/dictation"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/gallery"
	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/loadstats"
	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/nodejobs"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/publish"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/readiness"
	"taskto.ai/taskto/internal/recordstore"
	"taskto.ai/taskto/internal/removals"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/search"
	"taskto.ai/taskto/internal/server"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/serversettings"
	"taskto.ai/taskto/internal/shellterm"
	"taskto.ai/taskto/internal/skills"
	"taskto.ai/taskto/internal/spacedeletion"
	"taskto.ai/taskto/internal/speech"
	"taskto.ai/taskto/internal/toolapproval"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageinvoices"
	"taskto.ai/taskto/internal/usageprices"
	"taskto.ai/taskto/internal/webui"
	"taskto.ai/taskto/internal/whiteboard"
	"taskto.ai/taskto/internal/workspacedeletion"
)

var version = "dev"

const keepArg = "keep"

const activityFlushEvery = 5 * time.Second

func main() {
	if runtime.GOOS == "windows" {
		os.Exit(windowsCommand(os.Args[1:]))
	}
	if len(os.Args) > 1 && os.Args[1] == cliworker.HelperArg {
		os.Exit(cliworker.RunHelper())
	}
	if len(os.Args) == 2 && os.Args[1] == shellterm.HelperArg {
		os.Exit(shellterm.RunHelper())
	}
	if len(os.Args) > 1 && os.Args[1] == cliworker.ApproveArg {
		os.Exit(cliworker.RunApprove(os.Args[2:]))
	}
	if len(os.Args) == 3 && os.Args[1] == nodejobs.SuperviseArg {
		os.Exit(nodejobs.Supervise(os.Args[2], nodes.NewAwake(true, func(string) {}).Hold))
	}
	if len(os.Args) > 1 && os.Args[1] == "cli-worker" {
		if err := runCLIWorker(os.Args[2:], os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "taskto cli-worker:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "password-reset" || os.Args[1] == "grant-admin" || os.Args[1] == "cli-login" || os.Args[1] == "node" || os.Args[1] == "backup" || os.Args[1] == "backup-schedule" || os.Args[1] == "restore" || os.Args[1] == "restore-removals-log" || os.Args[1] == "conversations" || os.Args[1] == "records" || os.Args[1] == "agent-compact" || os.Args[1] == "internal-gate-bootstrap" || os.Args[1] == "internal-node-installer" || os.Args[1] == "internal-node-setup" || os.Args[1] == "oauth-broker") {
		os.Exit(subcommand(os.Args[1], os.Args[2:]))
	}

	environ := os.Environ()
	cfg, err := config.Load(os.Args[1:], os.Getenv, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "taskto:", err)
		os.Exit(2)
	}
	if cfg.ShowVersion {
		fmt.Println(version)
		return
	}

	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(signals)
	defer cancel()
	stopAsked := make(chan os.Signal, 1)
	signal.Notify(stopAsked, os.Interrupt, syscall.SIGTERM)
	var again *restarter
	if canRestart {
		again = newRestarter(os.Args, environ, cancel)
	}
	err = serve(ctx, cfg, nil, again)
	if again != nil && again.asked.Load() && !askedToStop(stop, stopAsked) {
		if err != nil {
			slog.Error("taskto stopped uncleanly before it starts again", "err", err)
		}
		err = again.startAgain()
	}
	if err != nil {
		stop()
		slog.Error("taskto stopped", "err", err)
		os.Exit(1)
	}
}

func windowsCommand(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "node", "internal-gate-bootstrap", "internal-node-installer", "internal-node-setup":
			return subcommand(args[0], args[1:])
		case cliworker.HelperArg:
			return cliworker.RunHelper()
		case cliworker.ApproveArg:
			return cliworker.RunApprove(args[1:])
		case nodejobs.SuperviseArg:
			if len(args) == 2 {
				return nodejobs.Supervise(args[1], nodes.NewAwake(true, func(string) {}).Hold)
			}
			return 2
		case keepArg:
			return runKeep(args[1:])
		case "-version", "--version":
			fmt.Println(version)
			return 0
		}
	}
	fmt.Fprintln(os.Stderr, "taskto: this build cannot run on Windows yet")
	return 1
}

func subcommand(name string, args []string) int {
	ctx := context.Background()
	if name != "node" && name != "cli-login" && name != "internal-gate-bootstrap" && name != "internal-node-installer" && name != "internal-node-setup" {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
	}
	var err error
	switch name {
	case "password-reset":
		err = runPasswordReset(ctx, args, os.Getenv, os.Stdout, os.Stderr)
	case "grant-admin":
		err = runGrantAdmin(ctx, args, os.Getenv, os.Stdout, os.Stderr)
	case "cli-login":
		err = runCLILogin(ctx, args, os.Getenv, os.Stdout, os.Stderr)
	case "node":
		err = runNodeGate(args)
	case "backup":
		err = runBackup(ctx, args, os.Getenv, os.Stdout, os.Stderr)
	case "backup-schedule":
		err = runBackupSchedule(ctx, args, os.Getenv, os.Stderr)
	case "restore":
		err = runRestore(ctx, args, os.Getenv, os.Stdin, os.Stderr)
	case "restore-removals-log":
		err = runRestoreRemovalsLog(ctx, args, os.Getenv, os.Stdin, os.Stderr)
	case "conversations":
		err = runConversations(ctx, args, os.Getenv, os.Stdout, os.Stderr)
	case "records":
		err = runRecords(ctx, args, os.Getenv, os.Stdin, os.Stdout, os.Stderr)
	case "agent-compact":
		err = runAgentCompact(ctx, args, os.Getenv, os.Stderr)
	case "oauth-broker":
		err = runOAuthBroker(ctx, args, os.Getenv, os.Stderr, nil)
	case "internal-gate-bootstrap":
		err = runGateBootstrap(args)
	case "internal-node-installer":
		err = runNodeInstaller(args)
	case "internal-node-setup":
		err = runNodeSetup(args)
	}
	switch {
	case errors.Is(err, flag.ErrHelp):
		return 0
	case err != nil:
		fmt.Fprintf(os.Stderr, "taskto %s: %v\n", name, err)
		return 1
	}
	return 0
}

type agentRuntime struct {
	state func() string
	ready func(context.Context) (*agentrt.Client, error)
	feed  *providers.Feed
	stop  func() error
}

func run(ctx context.Context, cfg config.Config, listening func(net.Addr)) error {
	return serve(ctx, cfg, listening, nil)
}

func serve(ctx context.Context, cfg config.Config, listening func(net.Addr), again *restarter) (result error) {
	ready := readiness.New(nil, readiness.StartTasks()...)
	ready.OnReady(func(after time.Duration) { slog.Info("taskto ready", "after_ms", after.Milliseconds()) })
	stuck := &shutdownReport{}
	defer func() { result = errors.Join(result, stuck.err()) }()
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("data directory: %w", err)
	}
	start, err := prepareHost(ctx, &cfg, os.Getenv, os.Unsetenv)
	if err != nil {
		return err
	}
	ssoProviders, ssoSecretEnv, hostMailPassword := start.ssoProviders, start.ssoSecretEnv, start.mailPassword
	lock, err := lockfile.DataDir(cfg.DataDir)
	if err != nil {
		return err
	}
	defer func() {
		if stuck.busy {
			keepLock(lock)
			slog.Error("shutdown: keeping the data directory's lock until the process exits")
			return
		}
		_ = lock.Close()
	}()
	dbPath := filepath.Join(cfg.DataDir, db.FileName)
	load := loadstats.New(nil)
	if err := removalsLogOutside(cfg); err != nil {
		return err
	}
	recorder := removals.NewRecorder()
	sqlDB, err := db.OpenServer(ctx, dbPath, load.Busy, recorder.BeforeCommit)
	if err != nil {
		return err
	}
	defer func() {
		if stuck.busy {
			slog.Error("shutdown: not closing the database, work that uses it is still running; the process is exiting")
			return
		}
		_ = sqlDB.Close()
		_ = recorder.Close()
	}()
	applied, err := db.Migrate(ctx, sqlDB)
	if err != nil {
		return err
	}
	for _, name := range applied {
		slog.Info("applied migration", "name", name)
	}
	key, err := serverkey.Load(cfg.DataDir)
	if err != nil {
		return err
	}
	var workersOn atomic.Bool
	settings, err := serversettings.New(sqlDB, key, cfg, serversettings.Options{Installs: installsOf(ctx, cfg, cliworker.TerminalSocket, workersOn.Load)})
	if err != nil {
		return err
	}
	if err := settings.DrawMissingBrandIcons(ctx); err != nil {
		slog.Warn("the installed app's icons couldn't be drawn from the server's icon", "err", err)
	}
	if again != nil {
		again.bind(cfg, sqlDB, key, workersOn.Load)
		settings.EnableRestart(again)
	}
	if err := startRefusingOtherHosts(ctx, sqlDB, settings); err != nil {
		return err
	}
	if cfg, err = settings.Overlay(ctx); err != nil {
		return err
	}
	workersOn.Store(cfg.CLIWorkers != "off")
	stopMirror, err := startAuditMirror(ctx, cfg, sqlDB, os.Stdout)
	if err != nil {
		return err
	}
	defer stopMirror()
	if err := refuseSavedPublicURL(ctx, cfg, settings); err != nil {
		return err
	}
	var agentOffNext atomic.Bool
	settings.Subscribe(func(next config.Config) { agentOffNext.Store(!next.Agent) })
	if err := startRemovals(ctx, cfg, sqlDB, recorder, settings.GraceReader()); err != nil {
		return err
	}
	removalsCtx, stopRemovals := context.WithCancel(ctx)
	removalsDone := make(chan struct{})
	go func() {
		defer close(removalsDone)
		recorder.Maintain(removalsCtx, sqlDB, time.Now)
	}()
	defer func() {
		stopRemovals()
		<-removalsDone
	}()
	if cfg.SSOProviders == "" {
		if ssoProviders, err = settings.RowProviders(ctx, cfg); err != nil {
			return err
		}
	}
	mailer, err := startMail(ctx, settings, hostMailPassword, cfg.PublicURL)
	if err != nil {
		return err
	}
	store := providers.NewStore(sqlDB, key)

	auditCtx, stopAudit := context.WithCancel(ctx)
	auditDone := make(chan struct{})
	go func() {
		defer close(auditDone)
		audit.Retain(auditCtx, sqlDB, settings.Policy("audit_retention"), time.Hour)
	}()
	defer func() {
		stopAudit()
		<-auditDone
	}()

	endedCtx, stopEnded := context.WithCancel(ctx)
	var endedRuns sync.WaitGroup
	endedRuns.Add(2)
	go func() {
		defer endedRuns.Done()
		auth.RetainEnded(endedCtx, sqlDB, time.Hour)
	}()
	go func() {
		defer endedRuns.Done()
		usage.Retain(endedCtx, sqlDB, time.Hour)
	}()
	defer func() {
		stopEnded()
		endedRuns.Wait()
	}()

	invoicesCtx, stopInvoices := context.WithCancel(ctx)
	invoicesDone := make(chan struct{})
	go func() {
		defer close(invoicesDone)
		usageinvoices.New(sqlDB, usageprices.New(sqlDB)).Retain(invoicesCtx, time.Hour)
	}()
	defer func() {
		stopInvoices()
		<-invoicesDone
	}()

	activity := agentactivity.New(sqlDB).Coalescing()
	activityCtx, stopActivity := context.WithCancel(ctx)
	var activityRuns sync.WaitGroup
	activityRuns.Add(2)
	go func() {
		defer activityRuns.Done()
		activity.Retain(activityCtx, time.Hour)
	}()
	go func() {
		defer activityRuns.Done()
		activity.FlushEvery(activityCtx, activityFlushEvery)
	}()
	defer func() {
		stopActivity()
		activityRuns.Wait()
	}()

	kb := knowledge.New(cfg.DataDir, knowledge.Options{
		MaxFileSize: cfg.KBMaxFileSize, LargeFileSize: cfg.KBLargeFileSize,
		MaxRepoSize: cfg.KBMaxRepoSize, MaxUnversionedSize: cfg.KBMaxUnversionedSize,
	})
	quotas := quota.New(sqlDB, quota.Limits{Workspace: cfg.StorageQuotaWorkspace, User: cfg.StorageQuotaUser}, kb)
	kb.SetQuota(quotas.KnowledgeCheck())
	settings.SetUsage(quotas)
	kb.SetSpaceCheck(access.SpaceRowCheck(sqlDB))
	if err := kb.Recover(ctx); err != nil {
		return err
	}
	turnLimit := instancelimits.NewCounter(instancelimits.Turns)
	turnLimit.SetLimit(cfg.MaxConcurrentTurns)
	settings.SetRunningTurns(turnLimit.Held)
	streamLimit := instancelimits.NewCounter(instancelimits.Streams)
	streamLimit.SetLimit(cfg.MaxOpenStreams)
	index := search.New(sqlDB, kb, store, search.Options{
		HTTPClient:  egressOf(cfg).Workspace.Client(search.EmbedTimeout),
		VectorCache: cfg.SearchVectorCache,
		Startup:     func(err error) { ready.Done(readiness.SearchSync, err) },
	})
	index.SetMaxDocuments(cfg.SearchMaxDocuments)
	stopSearch := index.Start(ctx)
	defer stopSearch()

	cliAccounts, stopCLI, err := startCLIWorkers(ctx, cfg, sqlDB, key)
	if err != nil {
		return err
	}
	defer func() { stuck.note("the CLI workers' proxy", stopCLI()) }()
	localTerminals, stopLocalTerminals, err := startLocalTerminals(ctx, cfg, sqlDB)
	if err != nil {
		return err
	}
	defer stopLocalTerminals()
	var pairedComputers *nodes.Service
	var browserComputers agentbrowser.Computers
	var browserRoutes agentbrowser.Routes
	modelComputers := computerModelsOf{}
	if cfg.PairedComputers {
		pairedComputers = nodes.New(sqlDB, key)
		pairedComputers.SetServerVersion(version)
		pairedComputers.SetOwnAddresses(browser.PublicAddress(cfg.PublicURL, cfg.SignInHostList()...))
		if cfg.ComputerTerminals {
			pairedComputers.EnableTerminals(cfg.InsecureCookies)
		}
		browserComputers = pairedComputers
		browserRoutes = pairedComputers
		modelComputers = computerModelsOf{list: pairedComputers, calls: pairedComputers}
	}
	browsers, purgeBrowsers, stopBrowsers := startBrowsers(cfg, cliAccounts, sqlDB, browserComputers, browserRoutes)
	defer stopBrowsers()

	stopWarmUp := startKnowledgeWarmUp(ctx, kb, allSpaces(sqlDB), warmUpWait, ready, readiness.Retry{})
	defer func() { stuck.note("the knowledge base's storage count", stopWarmUp()) }()

	spaces := access.New(sqlDB, nil)
	boardSvc := boards.New(sqlDB, spaces)
	scheduler := schedule.New(sqlDB, spaces, schedule.Options{})
	if err := boardSvc.EnableReminders(scheduler); err != nil {
		return err
	}
	integrationStore := integrations.NewStore(sqlDB, key)
	if err := integrationStore.BackfillFingerprints(ctx); err != nil {
		return fmt.Errorf("fingerprinting the integrations' webhook secrets: %w", err)
	}
	integrationOpts, managedCredential, err := integrationOptions(cfg, sqlDB, key)
	if err != nil {
		return err
	}
	integrationSvc := integrations.New(integrationStore, integrationOpts)
	hostSampler := hostmetrics.New(hostmetrics.Options{Dir: cfg.DataDir})
	stopHostMetrics := hostSampler.Start(ctx)
	defer stopHostMetrics()
	gallerySvc, stopGallery, err := startGallery(ctx, cfg, sqlDB, gallery.NewClient)
	if err != nil {
		return err
	}
	defer stopGallery()
	appSvc := apps.New(sqlDB, spaces).WithPlatform(apps.Platform{Boards: boardSvc, Docs: kb}.WithIntegrations(integrationSvc)).WithRetentionPolicy(settings.Policy("app_deleted_retention")).WithQuota(quotas).WithGallery(gallerySvc)
	integrationSvc.UseRecords(appSvc)
	integrationSvc.UseMessages(appSvc, appSvc)
	if err := appSvc.EnableReminders(scheduler); err != nil {
		return err
	}
	if err := boardSvc.ReconcileReminders(ctx); err != nil {
		return err
	}
	if err := appSvc.ReconcileReminderResyncs(ctx); err != nil {
		return err
	}
	if err := appSvc.ReconcileReminderCatchUps(ctx); err != nil {
		return err
	}
	if err := appSvc.EnableSchedules(scheduler); err != nil {
		return err
	}
	stopEffects := appSvc.StartOutbox(ctx)
	defer stopEffects()
	notifier, err := notifications.New(ctx, sqlDB, spaces, notifications.Options{Key: key, Contact: cfg.PushContact, Mail: mailer, PublicURL: cfg.PublicURL})
	if err != nil {
		return err
	}
	if err := notifier.AttachScheduler(scheduler); err != nil {
		return err
	}
	deletions := accountdeletion.New(accountdeletion.Options{
		DB: sqlDB, DataDir: cfg.DataDir, Scheduler: scheduler, Knowledge: kb, CLI: cliAccounts, Browsers: purgeBrowsers,
	})
	if err := deletions.Attach(); err != nil {
		return err
	}
	spacePurges := spacedeletion.NewPurger(spacedeletion.PurgeOptions{DB: sqlDB, DataDir: cfg.DataDir, Scheduler: scheduler, Knowledge: kb})
	if err := spacePurges.Attach(); err != nil {
		return err
	}
	workspacePurges := workspacedeletion.NewPurger(workspacedeletion.PurgeOptions{
		DB: sqlDB, DataDir: cfg.DataDir, Scheduler: scheduler, Spaces: spacePurges, Cleanups: deletions, WorkerAway: cliAccounts.WorkerAway,
	})
	if err := workspacePurges.Attach(); err != nil {
		return err
	}
	skillStore := skills.New(sqlDB, spaces).WithKnowledge(kb)
	routineSvc := routines.New(sqlDB)
	sharingGate := conversations.NewGate()
	cliAccounts.SetGate(sharingGate)
	policy := agentpolicy.New(sqlDB).WithRecorder(activity)
	skillStore.WithPolicy(policy)
	cliAccounts.SetPolicy(policy)
	spendCaps := budgets.LimitTurnsAfter(cliAccounts.Counted(), budgets.New(sqlDB, usageprices.New(sqlDB)), turnLimit)
	cliAccounts.SetBudgets(spendCaps)
	routineSvc.SetPolicy(policy)
	if cliAccounts.WorkerKind() == "container" {
		routineSvc.SetLoginCheck(cliaccounts.RoutineLogin)
		routineSvc.SetLimits(cliaccounts.RoutineLimit)
		routineSvc.SetCodingLogins(cliAccounts.RoutineAccounts, cliaccounts.ModelsOf)
		routineSvc.SetSpaces(cliAccounts.RoutineSpaces)
	}
	routineSvc.SetWaits(routineWaits{cliAccounts})
	recordStore := newRecordStore(sqlDB, spaces, quotas, recordstore.Limits{RecordBytes: cfg.RecordMaxKiB << 10, PageSize: cfg.RecordPageSize})
	var jobTools agenttools.JobTools
	if pairedComputers != nil {
		jobTools = pairedComputers.JobTools()
		pairedComputers.SetSignIns(cliAccounts)
	}
	toolApprovals := toolapproval.NewStore(sqlDB, nil)
	cliAccounts.SetToolApprovals(toolApprovals)
	tools := agenttools.New(agenttools.Options{
		Jobs:              jobTools,
		CLIWorkerMode:     cliAccounts.Mode(),
		IntegrationEgress: cfg.IntegrationEgressPolicy(),
		DB:                sqlDB, Key: key, Access: spaces, Boards: boardSvc, Apps: appSvc,
		Knowledge: kb, Search: index, Browser: browsers, Computers: computerFilesOf(pairedComputers),
		Integrations: integrations.NewStore(sqlDB, key), FileService: integrationSvc, Accounts: integrationSvc, Skills: skillStore, Routines: routineSvc,
		Gallery: gallerySvc, Gate: sharingGate, RecordStore: recordStore, Policy: policy,
		Approvals: toolApprovals, Activity: activity,
	})
	enableCLITools(cfg, cliAccounts, tools)
	activateNodeTools(cliAccounts, pairedComputers, tools, key)

	modelCalls := modelComputers.route(sqlDB, tools, policy)
	defer modelCalls.Close()
	var agent agentRuntime
	var convAgent conversations.Agent
	if cfg.Agent {
		convAgent = func(ctx context.Context) (conversations.Runtime, error) {
			c, err := agent.ready(ctx)
			if err != nil {
				return nil, err
			}
			return conversations.Client(c), nil
		}
	}
	convs := conversations.New(sqlDB, convAgent)
	cliAccounts.SetUnattended(routineSvc.Turns(), convs.ChildTurns())
	if cfg.Agent {
		agent, err = startAgent(ctx, cfg, store, toolsSocket(tools, cliAccounts, modelCalls), cliAccounts, modelComputers.list, ssoSecretEnv)
		if err != nil {
			return err
		}
		defer func() { stuck.note("the agent runtime's tools socket", agent.stop()) }()
		deletions.SetProviders(agent.feed.Sync)
		if pairedComputers != nil {
			pairedComputers.OnModelsChanged(agent.feed.Sync)
		}
		deletions.SetAgent(func(ctx context.Context) (conversations.Purger, error) {
			c, err := agent.ready(ctx)
			if err != nil {
				return nil, err
			}
			return c, nil
		})
		cliAccounts.SetModelWriter(cliModelWriter(agent.ready))
		tools.SetModelReader(toolModelReader(agent.ready))
	}
	defer func() {
		convsCtx, stopConvs := context.WithTimeout(context.Background(), conversationsWait)
		defer stopConvs()
		if err := closeConversations(convsCtx, convs); err != nil {
			stuck.note("the conversations' background work", fmt.Errorf("%w: %w", drain.ErrBusy, err))
		}
	}()
	convs.SetGate(sharingGate)
	convs.SetPolicy(policy)
	convs.SetBudgets(spendCaps)
	appSvc.SetPolicy(policy)
	if pairedComputers != nil {
		pairedComputers.SetWakeSender(wakeSender{conversations: convs})
		cliAccounts.SetNodeOfflineHook(pairedComputers.JobTurnFailed)
	}
	appSvc.SetAgentTurns(appTurns{conversations: convs})
	appSvc.WithSources(datasource.For(datasource.Services{Quota: quotas, Conversations: convs, AIUsage: cliAccounts.AIUsageSource()}).WithHost(hostSampler.Source(), auth.OperatorCheck(sqlDB)))
	convs.SetPublicURL(cfg.PublicURL)
	liveHub := live.New(live.Config{})
	liveHub.UseInstanceLimit(streamLimit)
	convs.UseInstanceStreamLimit(streamLimit)
	wireLoadSources(load, loadSourceParts{
		db: sqlDB, dataDir: cfg.DataDir, jobs: scheduler, convs: convs, cli: cliAccounts, hub: liveHub, browsers: browsers, host: hostSampler, turns: turnLimit,
	})
	convs.SetCapabilities(tools.Capability)
	convs.SetChildCapabilities(tools.ChildCapability)
	convs.SetAssistantTurns(tools.AssistantTurn)
	tools.SetConversations(convs)
	skillStore.SetConversationSelection(convs.SelectedSkills)
	convs.SetSkillIndex(skillStore.Index)
	convs.SetFileCheck(tools.AttachmentVersion)
	convs.SetTemplateName(appSvc.TemplateName)
	convs.SetPrivateSpaceCheck(spaces.IsPrivateTo)
	convs.SetImageReader(tools.AttachmentImage)
	cliAccounts.SetGuidance(convs)
	if worker := cliAccounts.FilesWorker(); worker != nil || cliAccounts.Placing() {
		cliFiles := clifiles.New(clifiles.Options{
			DB: sqlDB, Spaces: spaces, Knowledge: kb, Conversations: convs, Worker: worker, Nodes: cliAccounts.NodeFiles(), Policy: policy,
			Account: cliAccounts.Account, Limits: cliFileLimits(cfg), MaxFolders: cfg.CLIFilesPerPerson,
		})
		if err := cliFiles.Attach(scheduler); err != nil {
			return err
		}
		cliAccounts.SetFiles(cliFiles)
		spacePurges.SetWorkingFolders(cliFiles)
		convs.OnArchive(cliAccounts.ReleaseFilesOnArchive)
		convs.StartExpirySweep(cliFiles.ForgetDeleted)
		defer cliFiles.Close()
	}
	if cfg.Agent {
		index.SetConversations(convs)
	}
	convs.SetCLIQuestions(cliAccounts)
	convs.SetAccountSelector(cliAccounts)
	convs.SetComputerLoads(modelCalls)
	convs.SetAssistantCLIs(cliAccounts, tools.AssistantCLICapability)
	cliAccounts.SetAssistantPrincipals(convs)
	convs.SetChildCLICapability(tools.ChildCLICapability)
	convs.SetChildLogins(cliAccounts)
	cliAccounts.SetLimitWaits(convs)
	notifier.SetConversations(convs)
	notifier.SetPermissions(convs)
	convs.SetForeground(notifier.Foreground)
	cliAccounts.SetPermissionWatch(notifier.WatchPermissions)
	stopPush := notifier.Start(ctx)
	defer stopPush()
	providerSvc := providerAPI(store, agent.feed, egressOf(cfg))
	stopListing := providerSvc.Start(ctx)
	defer stopListing()
	cliAccounts.SetModelCatalog(providerSvc)
	convs.SetContinueModels(runnableModels(providerSvc, cliAccounts))
	providerSvc.SetComputers(modelComputers.list)
	providerSvc.SetReadiness(cliAccounts.Readiness)
	offered := offeredModels(policy, cliAccounts)
	providerSvc.SetFilter(offered)
	convs.SetModelFilter(offered)
	if err := convs.EnableSettling(scheduler); err != nil {
		return err
	}
	if err := convs.EnableChildren(ctx, scheduler, spaces); err != nil {
		return err
	}
	convs.StartTurnNotices()
	convs.StartTrashCleanup()
	convs.StartLegacyClassification()
	convs.StartExpirySweep(cliAccounts.SweepExpired)
	if err := routineSvc.Enable(scheduler); err != nil {
		return err
	}
	routineSvc.SetConversations(convs)
	routineSvc.SetModels(providerSvc.Choices)
	routineSvc.SetChecker(routineChecker{host: cliAccounts})
	if err := routineSvc.Reconcile(ctx); err != nil {
		return fmt.Errorf("arming the routines: %w", err)
	}
	endedRuns.Go(func() { routineSvc.Maintain(endedCtx, time.Hour) })
	if pairedComputers != nil {
		if err := pairedComputers.Attach(scheduler); err != nil {
			return err
		}
		if err := pairedComputers.Reconcile(ctx); err != nil {
			return fmt.Errorf("arming the pairing sweep: %w", err)
		}
		removedCtx, stopRemoved := context.WithCancel(ctx)
		removedDone := make(chan struct{})
		go func() {
			defer close(removedDone)
			pairedComputers.RetainRemoved(removedCtx, time.Hour)
		}()
		defer func() {
			stopRemoved()
			<-removedDone
		}()
	}
	directoryPull, err := directorySync(cfg, sqlDB, key, scheduler)
	if err != nil {
		return err
	}
	directoryPull.SetPublicURL(cfg.PublicURL)
	if err := directoryPull.Reconcile(ctx); err != nil {
		return fmt.Errorf("arming the directory pulls: %w", err)
	}
	stopDirectoryReconciling := directoryPull.StartReconciling(ctx)
	defer stopDirectoryReconciling()
	cliAccounts.StartUnattended()
	stopSchedule := scheduler.Start(ctx)
	defer func() {
		if !stopSchedule() {
			stuck.note("the scheduler", fmt.Errorf("%w: a job's handler did not return", drain.ErrBusy))
		}
	}()

	if cfg.InsecureCookies {
		slog.Warn("the session cookie is sent over plain http (insecure_cookies): use this only on localhost")
	}
	authOpts := auth.Options{SessionTTL: cfg.SessionLifetime(), SessionIdleTimeout: cfg.SessionIdleTimeout(), AccessTokenMaxAge: cfg.AccessTokenMaxAge(), InsecureCookies: cfg.InsecureCookies, TrustedProxies: cfg.TrustedProxyPrefixes(), Key: key,
		PublicURL: cfg.PublicURL, SignInHosts: cfg.SignInHostList(), SignInHostCheck: cfg.SignInHostCheckMode(), DisablePasswordLogin: cfg.DisablePasswordLogin,
		WorkspaceCreation: cfg.WorkspaceCreationMode(), AccountDeletionGrace: time.Duration(cfg.AccountDeletionDays) * 24 * time.Hour}
	authOpts.SSO = ssoProviders
	if len(ssoProviders) > 0 {
		slog.Info("single sign-on is on", "providers", len(ssoProviders), "public_url", cfg.PublicURL,
			"password_login", !cfg.DisablePasswordLogin)
	}
	for _, p := range authOpts.TrustedProxies {
		if (p.Addr().Is4() && p.Bits() < 24) || (!p.Addr().Is4() && p.Bits() < 64) {
			slog.Warn("trusted_proxies includes a broad range: every client inside it can set its own address for the login limits; list only your reverse proxy's address",
				"range", p.String())
		}
	}
	if e := egressOf(cfg); !e.Workspace.IsAny() || !e.Personal.IsAny() {
		slog.Info("provider accounts connect only where their egress policy allows",
			"workspace_accounts", e.Workspace.String(), "personal_accounts", e.Personal.String())
	}
	needed, err := auth.SetupNeeded(ctx, sqlDB)
	if err != nil {
		return err
	}
	if needed {
		authOpts.SetupToken = auth.NewSetupToken()
		slog.Info("first-run setup: no account exists yet; set up the owner with this setup token (POST /api/setup, see docs/install.md); it works until setup is done or the server restarts",
			"setup_token", authOpts.SetupToken)
	}
	maintenance := newMaintenance(ctx, stuck, stopWarmUp)
	defer maintenance.stop()
	stopIntegrationEvents := integrationSvc.StartEvents(ctx)
	defer stopIntegrationEvents()
	stopIntegrationPolling := integrationSvc.StartPolling(ctx)
	defer stopIntegrationPolling()
	stopMessagePolling := integrationSvc.StartMessagePolling(ctx)
	defer stopMessagePolling()
	stopIntegrationMessages := integrationSvc.StartMessages(ctx)
	defer stopIntegrationMessages()
	var accounts *auth.Service
	var whiteboards *whiteboard.Service
	dictationSvc := dictationService(cfg, sqlDB, key, kb)
	speechSvc := speechService(cfg, sqlDB, key, convs)
	liveConsumers := serversettings.Consumers{Dictation: dictationSvc, Speech: speechSvc}
	settings.ResumeSaved(ctx, liveConsumers)
	handler, err := server.New(version, sqlDB, server.Options{
		Load:             load,
		SpaceDeleteGrace: cfg.SpaceDeletionGrace(),
		PublishReady:     func(svc *publish.Service) { maintenance.run(svc.Maintain); maintenance.run(svc.MaintainDomains) },
		AccountsReady: func(svc *auth.Service) {
			accounts = svc
			svc.SetDeletionScheduler(deletions)
			directoryPull.SetProvisioner(svc.ProvisionedFeed(auth.ProvisionedByDirectory))
			consumers := liveConsumers
			consumers.Knowledge, consumers.Quota, consumers.Notifications, consumers.Accounts, consumers.Grace = kb, quotas, notifier, svc, svc
			consumers.Sessions, consumers.Tokens, consumers.Hosts = svc, svc, svc
			consumers.Turns, consumers.Streams, consumers.Search = turnLimit, streamLimit, index
			notifier.SetTokenCap(svc.AccessTokenMaxAge)
			settings.BindLive(consumers)
		},
		Notifications:     notifier,
		Activity:          activity,
		Routines:          routineSvc,
		Records:           recordStore,
		Scheduler:         scheduler,
		Auth:              authOpts,
		DataDir:           cfg.DataDir,
		AgentState:        agent.state,
		AgentOffNext:      agentOffNext.Load,
		Ready:             ready,
		Providers:         providerSvc,
		Search:            index,
		Conversations:     convs,
		Live:              liveHub,
		Tools:             tools,
		CLIAccounts:       cliAccounts,
		Browser:           browsers,
		Nodes:             pairedComputers,
		LocalTerminals:    localTerminals,
		Dictation:         dictationSvc,
		Speech:            speechSvc,
		Integrations:      integrationSvc,
		ManagedCredential: managedCredential,
		Directory:         directoryPull,
		ServerSettings:    settings,
		Gallery:           gallerySvc,
		BackupDataDir:     cfg.DataDir,
		UpdateStatusDir:   cfg.UpdateStatusDir,
		UpdateRequestDir:  cfg.UpdateRequestDir,
		CapacityReportDir: cfg.CapacityReportDir,
		RestoreDrillDir:   cfg.RestoreDrillDir,
		Quota:             quotas,
		HostMetrics:       hostSampler,
		Mail:              mailer,
		WhiteboardsReady: func(svc *whiteboard.Service) {
			whiteboards = svc
			maintenance.run(func(ctx context.Context) {
				recoverWhiteboards(ctx, svc.Recover, ready, readiness.Retry{})
			})
			maintenance.run(func(ctx context.Context) { svc.MaintainImages(ctx, time.Hour) })
		},
		AppsReady: func(svc *apps.Service) {
			deletions.SetApps(svc)
			maintenance.run(func(ctx context.Context) { svc.Maintain(ctx, 10*time.Minute) })
		},
	})
	if err != nil {
		return err
	}
	if err := deletions.Reconcile(ctx); err != nil {
		return err
	}
	maintenance.run(func(ctx context.Context) { deletions.Maintain(ctx, 10*time.Minute) })
	maintenance.run(func(ctx context.Context) { spacePurges.Maintain(ctx, 10*time.Minute) })
	maintenance.run(func(ctx context.Context) { workspacePurges.Maintain(ctx, 10*time.Minute) })

	inflight := drain.New()
	srv := &http.Server{
		Handler:           inflight.Handler(wrapHandler(handler, sqlDB, liveHub)),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	srv.RegisterOnShutdown(convs.EndStreams)
	srv.RegisterOnShutdown(liveHub.EndStreams)
	ln, err := listen(ctx, cfg.Addr)
	if err != nil {
		return err
	}
	if path := homeSocketPath(cfg); path != "" {
		maintenance.run(func(ctx context.Context) { serveHomeSocket(ctx, path, pairedComputers, inflight) })
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	_, webBuilt := webui.FS()
	slog.Info("taskto listening", "addr", ln.Addr().String(), "version", version,
		"database", dbPath, "web_app_built", webBuilt, "agent", cfg.Agent, "cli_workers", cliAccounts.Mode(),
		"trusted_proxies", cfg.TrustedProxies)
	if listening != nil {
		listening(ln.Addr())
	}

	var listenErr error
	select {
	case listenErr = <-errc:
		slog.Error("the listener failed; shutting down", "err", listenErr)
	case <-ctx.Done():
	}
	stopLocalTerminals()
	var computersErr error
	err, computersErr = stopServing(inflight, srv, pairedComputers, shutdownGrace, handlerWait)
	if listenErr == nil {
		if serveErr := <-errc; !errors.Is(serveErr, http.ErrServerClosed) {
			listenErr = serveErr
		}
	}
	stuck.note("the server's requests", err)
	stuck.note("the paired computers' tunnels", computersErr)
	if whiteboards != nil {
		saveCtx, stopSave := context.WithTimeout(context.Background(), whiteboardWait)
		whiteboards.Close(saveCtx)
		stopSave()
	}
	idleCtx, stopIdle := context.WithTimeout(context.Background(), emailWait)
	defer stopIdle()
	if err := accounts.Shutdown(idleCtx); err != nil {
		slog.Warn("shutting down with emails still being made")
		stuck.note("the emails being made", fmt.Errorf("%w: %w", drain.ErrBusy, err))
	}
	return listenErr
}

var (
	heldLocksMu sync.Mutex
	heldLocks   []*os.File
)

func keepLock(f *os.File) {
	heldLocksMu.Lock()
	defer heldLocksMu.Unlock()
	heldLocks = append(heldLocks, f)
}

var (
	shutdownGrace = defaultShutdownGrace
	wrapHandler   = func(h http.Handler, _ *sql.DB, _ *live.Hub) http.Handler { return h }
	listen        = func(ctx context.Context, addr string) (net.Listener, error) {
		return new(net.ListenConfig).Listen(ctx, "tcp", addr)
	}
)

func egressOf(cfg config.Config) providers.Egress {
	ws, personal := cfg.Egress()
	return providers.Egress{Workspace: ws, Personal: personal}
}

func runnableModels(p *providers.Service, cli *cliaccounts.Service) conversations.Models {
	return func(ctx context.Context, pr conversations.Principal, stop func(providers.Choice) bool) ([]providers.Choice, error) {
		all, err := p.Choices(ctx, pr.Workspace, pr.User)
		if err != nil {
			return nil, err
		}
		return cli.RunnableChoices(ctx, pr, all, stop)
	}
}

func offeredModels(policy agentpolicy.Admitter, cli *cliaccounts.Service) providers.Filter {
	return func(ctx context.Context, workspace, user int64, choices []providers.Choice) ([]providers.Choice, error) {
		allowed, err := agentpolicy.PermitChoices(ctx, policy, workspace, choices)
		if err != nil {
			return nil, err
		}
		return cli.PermitChoices(ctx, workspace, user, allowed)
	}
}

func providerAPI(store *providers.Store, feed *providers.Feed, e providers.Egress) *providers.Service {
	s := providers.New(store, feed)
	s.SetEgress(e)
	return s
}

func speechService(cfg config.Config, sqlDB *sql.DB, key *serverkey.Key, replies speech.Replies) *speech.Service {
	c := speech.Config{DB: sqlDB, Key: key, Egress: egressOf(cfg).Workspace, Replies: replies}
	c.NewLocal = func(string) (speech.Engine, error) { return speech.NewLocal(cfg.SpeechCacheDir(), c.Egress), nil }
	if cfg.LocalSpeech() != "off" {
		c.Local, _ = c.NewLocal(cfg.LocalSpeech())
	}
	return speech.New(c)
}

func dictationService(cfg config.Config, sqlDB *sql.DB, key *serverkey.Key, kb *knowledge.Store) *dictation.Service {
	c := dictation.Config{
		DB: sqlDB, Key: key, Docs: kb, Egress: egressOf(cfg).Workspace,
		Addons: dictation.DetectAddons(cfg.AddonsDirectory()), Scratch: cfg.DictationCacheDir(),
	}
	c.NewLocal = func(model string) (dictation.Local, error) { return dictation.NewLocal(model, cfg.DictationCacheDir()) }
	if model := cfg.LocalDictation(); model != "off" {
		local, err := c.NewLocal(model)
		if err != nil {
			slog.Error("dictation: no local speech model", "err", err)
		} else {
			c.Local = local
			slog.Info("dictation: local speech model", "model", model, "state", local.State().State, "dir", cfg.DictationCacheDir())
		}
	}
	for _, a := range c.Addons {
		slog.Info("dictation: add-on installed", "addon", a.ID, "path", a.Path)
	}
	return dictation.New(c)
}

func integrationEgress(cfg config.Config) *egress.Policy {
	p := cfg.IntegrationEgressPolicy()
	return &p
}

func toolModelReader(ready func(context.Context) (*agentrt.Client, error)) agenttools.ModelReader {
	return func(ctx context.Context, conversation int64) (string, string, error) {
		c, err := ready(ctx)
		if err != nil {
			return "", "", err
		}
		m, err := c.Model(ctx, conversation)
		return m.Provider, m.ModelID, err
	}
}

func cliModelWriter(ready func(context.Context) (*agentrt.Client, error)) cliaccounts.ModelWriter {
	return cliaccounts.ModelWriter{
		Revision: func(ctx context.Context, conversation int64) (int64, error) {
			c, err := ready(ctx)
			if err != nil {
				return 0, err
			}
			current, err := c.Model(ctx, conversation)
			return current.Revision, err
		},
		Set: func(ctx context.Context, conversation int64, provider, modelID string, expect int64) (int64, error) {
			c, err := ready(ctx)
			if err != nil {
				return 0, err
			}
			revision, err := c.SetModel(ctx, conversation, expect, agentrt.ModelRef{Provider: provider, ModelID: modelID})
			return revision, modelOutcome(err)
		},
		Read: func(ctx context.Context, conversation int64) (string, string, error) {
			c, err := ready(ctx)
			if err != nil {
				return "", "", err
			}
			m, err := c.Model(ctx, conversation)
			return m.Provider, m.ModelID, err
		},
	}
}

func newRecordStore(sqlDB *sql.DB, spaces *access.Checker, quotas *quota.Service, limits recordstore.Limits) *recordstore.Service {
	s := recordstore.New(sqlDB, spaces).WithQuota(quotas)
	s.SetLimits(limits)
	return s
}
