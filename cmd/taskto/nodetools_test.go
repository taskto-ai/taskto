package main

import (
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/nodes"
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
	}
}
