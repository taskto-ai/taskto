package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/loadstats"
	"taskto.ai/taskto/internal/schedule"
)

func loadParts(t *testing.T) loadSourceParts {
	t.Helper()
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	jobs := schedule.New(sqlDB, nil, schedule.Options{})
	for _, k := range []schedule.Kind{"beta", "alpha"} {
		if err := jobs.Register(k, func(context.Context, schedule.Job) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	m := browser.NewManager(browser.Config{Host: &browser.LocalHost{}, Max: 5})
	t.Cleanup(m.Close)
	return loadSourceParts{
		db: sqlDB, dataDir: t.TempDir(), jobs: jobs,
		convs:    conversations.New(sqlDB, nil),
		cli:      cliaccounts.New(nil, cliaccounts.Off, nil),
		hub:      live.New(live.Config{MaxStreams: 7}),
		browsers: agentbrowser.New(m, nil, nil),
		host:     hostmetrics.New(hostmetrics.Options{Dir: t.TempDir()}),
		turns:    instancelimits.NewCounter(instancelimits.Turns),
	}
}

func TestLoadSourcesReadTheLiveObjectsAndLeaveWhatIsNotInThisProcessUnavailable(t *testing.T) {
	p := loadParts(t)
	ctx := context.Background()
	now := time.Date(2030, 1, 2, 9, 0, 0, 0, time.UTC)
	src := loadSources(p)

	release, err := p.convs.Gate().Use(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	changed := make(chan struct{})
	go func() {
		done, err := p.convs.Gate().Change(ctx, 1)
		if err == nil {
			done()
		}
		close(changed)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if c, _ := p.convs.Gate().Counts(); c.Waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the change never waited")
		}
		time.Sleep(time.Millisecond)
	}
	turns, err := src.Turns(ctx, now)
	if err != nil || turns.Running != 1 || turns.Queued != 1 {
		t.Fatalf("turns %+v %v", turns, err)
	}

	p.turns.SetLimit(4)
	defer p.turns.Force()()
	defer p.turns.Force()()
	agentTurns, err := src.AgentTurns(ctx, now)
	if err != nil || agentTurns.Running != 2 || agentTurns.Max != 4 {
		t.Fatalf("agent turns %+v %v", agentTurns, err)
	}

	if _, _, _, err := p.hub.Subscribe(ctx, live.Topic{Kind: "k"}, 1); err != nil {
		t.Fatal(err)
	}
	streams, err := src.Streams(ctx, now)
	if err != nil || streams.Open != 1 || streams.Topics != 1 || streams.MaxPerPerson != 7 {
		t.Fatalf("streams %+v %v", streams, err)
	}

	convStreams, err := src.ConversationStreams(ctx, now)
	if err != nil || convStreams.Open != 0 || convStreams.BusiestPerson != 0 || convStreams.MaxPerPerson != 16 {
		t.Fatalf("conversation streams %+v %v", convStreams, err)
	}

	browsers, err := src.Browsers(ctx, now)
	if err != nil || browsers.Running != 0 || browsers.Max != 5 {
		t.Fatalf("browsers %+v %v", browsers, err)
	}

	queues, err := src.Queues(ctx, now)
	if err != nil || len(queues.Jobs) != 2 || queues.Jobs[0].Kind != "alpha" || queues.Jobs[1].Kind != "beta" {
		t.Fatalf("queues %+v %v", queues, err)
	}

	backup, err := src.Backup(ctx, now)
	if err != nil || backup.Health != "none" {
		t.Fatalf("backup %+v %v", backup, err)
	}

	if _, err := src.CLITurns(ctx, now); err == nil {
		t.Fatal("CLI turns with the workers off were answered")
	}
	if _, err := src.Host(ctx, now); err == nil {
		t.Fatal("an unstarted sampler was answered")
	}
}

func TestWireLoadSourcesGivesTheLoadRouteItsGauges(t *testing.T) {
	load := loadstats.New(nil)
	if g := load.Gauges(context.Background()); g.Turns != nil || g.Streams != nil {
		t.Fatalf("gauges before wiring: %+v", g)
	}
	wireLoadSources(load, loadParts(t))
	g := load.Gauges(context.Background())
	if g.Turns == nil || g.Streams == nil || g.ConversationStreams == nil || g.Queues == nil || g.Browsers == nil || g.Backup == nil {
		t.Fatalf("gauges after wiring: %+v", g)
	}
	if g.CLITurns != nil || g.Host != nil {
		t.Fatalf("figures that are not in this process were reported: %+v", g)
	}
}

func fakeWorkerSocket(t *testing.T, handler http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "lw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "w.sock")
	ln, err := new(net.ListenConfig).Listen(context.Background(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return socket
}

func containerParts(t *testing.T, socket string) loadSourceParts {
	t.Helper()
	p := loadParts(t)
	p.cli = cliaccounts.New(nil, cliaccounts.Container, cliaccounts.RemoteWorker(cliworker.NewRemote(socket)))
	p.browsers = agentbrowser.New(browser.NewRemote(socket), nil, nil)
	return p
}

func TestLoadSourcesReadTheCLIWorkerAcrossItsSocketInContainerMode(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /occupancy", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"running":2,"waiting":1,"max_turns":8,"max_per_user":3,"busiest_person":2}`))
	})
	mux.HandleFunc("GET /browser/occupancy", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"running":1,"max":4}`))
	})
	src := loadSources(containerParts(t, fakeWorkerSocket(t, mux)))
	ctx := context.Background()
	now := time.Now()

	cli, err := src.CLITurns(ctx, now)
	want := loadstats.CLITurns{Running: 2, Waiting: 1, MaxTurns: 8, MaxTurnsPerPerson: 3, BusiestPerson: 2}
	if err != nil || cli != want {
		t.Fatalf("cli turns %+v %v", cli, err)
	}
	browsers, err := src.Browsers(ctx, now)
	if err != nil || browsers != (loadstats.Browsers{Running: 1, Max: 4}) {
		t.Fatalf("browsers %+v %v", browsers, err)
	}
}

func TestLoadGaugesOfAWorkerThatFailsAreNullAndNeverZero(t *testing.T) {
	fail := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "down", http.StatusInternalServerError) })
	garbled := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":-3}`)) })
	slow := make(chan struct{})
	t.Cleanup(func() { close(slow) })
	hung := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-slow })
	for name, socket := range map[string]string{
		"an error":  fakeWorkerSocket(t, fail),
		"nonsense":  fakeWorkerSocket(t, garbled),
		"no answer": fakeWorkerSocket(t, hung),
		"no socket": filepath.Join(t.TempDir(), "none.sock"),
	} {
		t.Run(name, func(t *testing.T) {
			load := loadstats.New(nil)
			wireLoadSources(load, containerParts(t, socket))
			g := load.Gauges(context.Background())
			if g.CLITurns != nil || g.Browsers != nil {
				t.Fatalf("a worker that failed was reported as a figure: %+v %+v", g.CLITurns, g.Browsers)
			}
			if g.Turns == nil || g.ConversationStreams == nil {
				t.Fatalf("the figures of this process were lost: %+v", g)
			}
		})
	}
}

func TestAHungWorkerDelaysTheLoadGaugesByOneReadNotTwo(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	hung := fakeWorkerSocket(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	load := loadstats.New(nil)
	wireLoadSources(load, containerParts(t, hung))
	start := time.Now()
	g := load.Gauges(context.Background())
	if g.CLITurns != nil || g.Browsers != nil {
		t.Fatalf("a hung worker was reported as a figure: %+v %+v", g.CLITurns, g.Browsers)
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Fatalf("the two worker reads ran one after the other: %v", took)
	}
}
