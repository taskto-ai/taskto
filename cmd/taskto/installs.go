package main

import (
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/serversettings"
)

func installsOf(ctx context.Context, host config.Config, terminalSocket string, workersOn func() bool) serversettings.Installs {
	return serversettings.Installs{
		Agent: sync.OnceValue(func() bool { return agentUsable(ctx, host) }),
		Worker: func(ctx context.Context, setting string) serversettings.Install {
			state := workerInstall(ctx, host.CLIWorkerSocket, terminalSocket, setting)
			if state != serversettings.InstallReady || setting != "cli_workers" || workersOn() {
				return state
			}
			if err := proxyCanListen(ctx, host.CLIProxyListen); err != nil {
				slog.Warn("the CLI workers can't be turned on: their proxy can't listen on its address (-cli-proxy-listen)", "err", err)
				return serversettings.InstallProxyBlocked
			}
			return state
		},
	}
}

func proxyCanListen(ctx context.Context, listen string) error {
	if listen == "" || strings.HasPrefix(listen, "unix:") {
		return nil
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", listen)
	if err != nil {
		return err
	}
	return ln.Close()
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
