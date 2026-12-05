package main

import (
	"sync"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/serverkey"
)

func TestTheComputersToolsAreServedOnlyWithTheComputersOnTheCLIOnAndAKey(t *testing.T) {
	sqlDB := cliWorkersDB(t)
	key := testKey(t)
	tools := agenttools.New(agenttools.Options{DB: sqlDB, Key: key})
	computers := nodes.New(sqlDB, key)
	t.Cleanup(func() { _ = computers.Close() })
	on := cliaccounts.New(sqlDB, cliaccounts.Local, nil)
	off := cliaccounts.New(sqlDB, cliaccounts.Off, nil)
	for name, c := range map[string]struct {
		cli       *cliaccounts.Service
		computers *nodes.Service
		withKey   bool
		want      bool
	}{
		"everything on":         {on, computers, true, true},
		"the computers off":     {on, nil, true, false},
		"the CLI workers off":   {off, computers, true, false},
		"no server key":         {on, computers, false, false},
		"the computers and CLI": {off, nil, true, false},
	} {
		k := key
		if !c.withKey {
			k = nil
		}
		if got := enableNodeTools(c.cli, c.computers, tools, k); got != c.want {
			t.Errorf("%s: enabled = %v, want %v", name, got, c.want)
		}
		if c.want && (!c.cli.MintsNodeTools() || !c.computers.ServesTools()) {
			t.Errorf("%s: the key is installed %v and the route is served %v", name, c.cli.MintsNodeTools(), c.computers.ServesTools())
		}
		if !c.want && c.computers != nil && c.computers != computers && c.computers.ServesTools() {
			t.Errorf("%s: the route is served", name)
		}
	}
}

type activation struct {
	computers, enabled, keyed, served bool
	called                            int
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
			if got.called != 1 || got.computers != c.computers || got.enabled != c.want || got.keyed != c.want || got.served != c.want {
				t.Fatalf("activation = %+v, want enabled %v", *got, c.want)
			}
		})
	}
}
