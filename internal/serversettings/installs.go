package serversettings

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

type Install string

const (
	InstallReady       Install = "ready"
	InstallMissing     Install = "missing"
	InstallUnsupported Install = "unsupported"

	InstallProxyBlocked Install = "proxy_blocked"
)

var installedSettings = strings.Fields(`agent cli_workers terminals`)

type Installs struct {
	Agent  func() bool
	Worker func(ctx context.Context, setting string) Install
}

func (s *Service) agentUsable() bool { return s.installs.Agent != nil && s.installs.Agent() }

func (s *Service) installOf(ctx context.Context, name string) Install {
	if name == "agent" {
		if s.agentUsable() {
			return InstallReady
		}
		return InstallUnsupported
	}
	if s.installs.Worker == nil {
		return InstallUnsupported
	}
	return s.installs.Worker(ctx, name)
}

func (s *Service) changedInstalls(ctx context.Context, changes []Change) map[string]Install {
	out := map[string]Install{}
	for _, c := range changes {
		if slices.Contains(installedSettings, c.Name) && out[c.Name] == "" {
			out[c.Name] = s.installOf(ctx, c.Name)
		}
	}
	return out
}

func (s *Service) addInstalls(ctx context.Context, list List) {
	for i, item := range list.Settings {
		if slices.Contains(installedSettings, item.Name) {
			list.Settings[i].Install = s.installOf(ctx, item.Name)
		}
	}
}

func (s *Service) changeable(d Descriptor) bool {
	return s.editable(d) && (d.Name != "cli_workers" || s.host.CLIWorkerSocket != "")
}

func (s *Service) usableOnScreen(name, value string) bool {
	switch name {
	case "cli_workers":
		return value == "off" || value == "container" && s.host.CLIWorkerSocket != ""
	case "terminals":
		on, err := strconv.ParseBool(value)
		return err == nil && (!on || s.host.CLIWorkerSocket != "")
	case "agent":
		on, err := strconv.ParseBool(value)
		return err == nil && (!on || s.agentUsable())
	}
	return true
}
