//go:build !unix

package main

import (
	"context"
	"errors"
	"io"
	"net/http"

	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/providers"
)

func startAgent(context.Context, config.Config, *providers.Store, http.Handler, *cliaccounts.Service, providers.Computers, []string) (agentRuntime, error) {
	return agentRuntime{}, errors.New("agent runtime: needs Linux, macOS or another Unix system")
}

func agentSocketFits(string) error { return errors.New("agent runtime: needs a Unix system") }

func agentFiles(config.Config) error { return errors.New("agent runtime: needs a Unix system") }

func runAgentCompact(context.Context, []string, func(string) string, io.Writer) error {
	return errors.New("agent compaction needs a Unix system")
}

func runConversations(context.Context, []string, func(string) string, io.Writer, io.Writer) error {
	return errors.New("needs the agent runtime, which needs Linux, macOS or another Unix system")
}
