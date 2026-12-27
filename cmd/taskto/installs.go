package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/serversettings"
)

func installsOf(ctx context.Context, host config.Config, terminalSocket string) serversettings.Installs {
	return serversettings.Installs{
		Agent: sync.OnceValue(func() bool { return agentUsable(ctx, host) }),
		Worker: func(ctx context.Context, setting string) serversettings.Install {
			return workerInstall(ctx, host.CLIWorkerSocket, terminalSocket, setting)
		},
	}
}

func agentUsable(ctx context.Context, host config.Config) bool {
	if agentFiles(host) != nil || agentSocketFits(host.DataDir) != nil {
		return false
	}
	return host.Agent || host.UnsafePrivilegedAgents || len(privcheck.Process{}.Problems(ctx)) == 0
}

func workerInstall(ctx context.Context, cliSocket, terminalSocket, setting string) serversettings.Install {
	if cliSocket == "" {
		return serversettings.InstallUnsupported
	}
	if setting == "terminals" {
		if info, err := os.Stat(filepath.Dir(terminalSocket)); err != nil || !info.IsDir() {
			return serversettings.InstallUnsupported
		}
		if !cliworker.TerminalAnswers(ctx, terminalSocket) {
			return serversettings.InstallMissing
		}
		return serversettings.InstallReady
	}
	remote := cliworker.NewRemote(cliSocket)
	defer remote.CloseIdle()
	if _, err := remote.Occupancy(ctx); err != nil {
		return serversettings.InstallMissing
	}
	return serversettings.InstallReady
}
