package main

import (
	"sync"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/serverkey"
)

func TestTheComputersToolsAreServedOnlyWithTheComputersOnTheCLIOnAndAKey(t *testing.T) {
	sqlDB := cliWorkersDB(t)
	key := testKey(t)
	tools := agenttools.New(agenttools.Options{DB: sqlDB, Key: key, Policy: agentpolicy.New(sqlDB)})
	computers := nodes.New(sqlDB, key)
	t.Cleanup(func() { _ = computers.Close() })
	for name, c := range map[string]struct {
		mode      cliaccounts.Mode
		computers *nodes.Service
		withKey   bool
		want      bool
	}{
		"everything on":         {cliaccounts.Local, computers, true, true},
		"the computers off":     {cliaccounts.Local, nil, true, false},
		"the CLI workers off":   {cliaccounts.Off, computers, true, false},
		"no server key":         {cliaccounts.Local, computers, false, false},
		"the computers and CLI": {cliaccounts.Off, nil, true, false},
	} {
		cli := cliaccounts.New(sqlDB, c.mode, nil)
		t.Cleanup(cli.Close)
		k := key
		if !c.withKey {
			k = nil
		}
		if got := enableNodeTools(cli, c.computers, tools, k); got != c.want {
			t.Errorf("%s: enabled = %v, want %v", name, got, c.want)
		}
		if c.want && (!cli.MintsNodeTools() || !c.computers.ServesTools()) {
			t.Errorf("%s: the key is installed %v and the route is served %v", name, cli.MintsNodeTools(), c.computers.ServesTools())
		}
		if c.want && (!cli.AsksNodeApprovals() || !c.computers.ServesApprovals()) {
			t.Errorf("%s: approvals asked %v and served %v", name, cli.AsksNodeApprovals(), c.computers.ServesApprovals())
		}
		if !c.want && cli.AsksNodeApprovals() {
			t.Errorf("%s: approvals are asked with the switches off", name)
		}
		if cli.Placing() != c.want {
			t.Errorf("%s: placing on computers = %v, want %v", name, cli.Placing(), c.want)
		}
		if cli.Reaping() != c.want {
			t.Errorf("%s: reaping owed stops = %v, want %v", name, cli.Reaping(), c.want)
		}
	}
}

type activation struct {
	computers, enabled, keyed, served, placing, reaping bool
	called                                              int
}

func recordActivation(t *testing.T) (*activation, *sync.Mutex) {
	t.Helper()
	old := activateNodeTools
	t.Cleanup(func() { activateNodeTools = old })
	var mu sync.Mutex
	got := &activation{}
	activateNodeTools = func(cli *cliaccounts.Service, computers *nodes.Service, tools *agenttools.Service, key *serverkey.Key) bool {
		enabled := old(cli, computers, tools, key)
		mu.Lock()
		defer mu.Unlock()
		got.called++
		got.computers, got.enabled, got.keyed = computers != nil, enabled, cli.MintsNodeTools()
		got.served = computers != nil && computers.ServesTools()
		got.placing, got.reaping = cli.Placing(), cli.Reaping()
		return enabled
	}
	return got, &mu
}

func TestARunActivatesTheComputersToolsOnlyWithTheComputersAndTheCLIWorkersOn(t *testing.T) {
	for name, c := range map[string]struct {
		computers bool
		workers   string
		want      bool
	}{
		"both on":             {true, "local", true},
		"the computers off":   {false, "local", false},
		"the CLI workers off": {true, "off", false},
		"neither":             {false, "off", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, mu := recordActivation(t)
			cfg := mountedConfig(t, t.TempDir(), c.computers)
			cfg.CLIWorkers = c.workers
			cfg.UnsafePrivilegedAgents = privilegedTestMachine(t)
			_, stop := runMounted(t, cfg)
			if err := stop(); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if got.called != 1 || got.computers != c.computers || got.enabled != c.want || got.keyed != c.want || got.served != c.want || got.placing != c.want || got.reaping != c.want {
				t.Fatalf("activation = %+v, want enabled %v", *got, c.want)
			}
		})
	}
}
