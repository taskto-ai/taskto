package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/hostmetrics"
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

	if _, _, _, err := p.hub.Subscribe(ctx, live.Topic{Kind: "k"}, 1); err != nil {
		t.Fatal(err)
	}
	streams, err := src.Streams(ctx, now)
	if err != nil || streams.Open != 1 || streams.Topics != 1 || streams.MaxPerPerson != 7 {
		t.Fatalf("streams %+v %v", streams, err)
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
	if g.Turns == nil || g.Streams == nil || g.Queues == nil || g.Browsers == nil || g.Backup == nil {
		t.Fatalf("gauges after wiring: %+v", g)
	}
	if g.CLITurns != nil || g.Host != nil {
		t.Fatalf("figures that are not in this process were reported: %+v", g)
	}
}
