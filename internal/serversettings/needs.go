package serversettings

import (
	"slices"

	"taskto.ai/taskto/internal/config"
)

var featureSwitches = []string{"paired_computers", "computer_terminals", "browser", "agent", "cli_workers", "terminals"}

func (s *Service) checkNeeds(next map[string]row, writes []write, installs map[string]Install) error {
	if !slices.ContainsFunc(writes, func(w write) bool { return slices.Contains(featureSwitches, w.d.Name) }) {
		return nil
	}
	written := func(name string) bool {
		return slices.ContainsFunc(writes, func(w write) bool { return w.d.Name == name })
	}
	want := s.host.Clone()
	for _, d := range s.descs {
		r, ok := next[d.Name]
		if ok && r.value != nil && slices.Contains(featureSwitches, d.Name) && s.live(d) && (written(d.Name) || s.usableOnScreen(d.Name, *r.value)) {
			if err := want.Set(d.Flag, *r.value); err != nil {
				return &Error{Setting: d.Name, Kind: KindInvalid, Reason: ReasonRejected}
			}
		}
	}
	for _, w := range writes {
		reason := missingNeed(w.d.Name, want)
		if reason == "" && w.change.Value != nil {
			reason = missingInstall(w.d.Name, want, installs)
		}
		if reason != "" {
			return &Error{Setting: w.d.Name, Kind: KindInvalid, Reason: reason}
		}
	}
	return nil
}

func missingNeed(name string, want config.Config) Reason {
	workersOff := want.CLIWorkers == "" || want.CLIWorkers == "off"
	switch {
	case name == "computer_terminals" && want.ComputerTerminals && !want.PairedComputers:
		return ReasonNeedsComputers
	case name == "paired_computers" && want.ComputerTerminals && !want.PairedComputers:
		return ReasonTerminalsOn
	case name == "browser" && want.Browser && workersOff:
		return ReasonNeedsCLIWorkers
	case name == "terminals" && want.Terminals && want.CLIWorkers != "container":
		return ReasonNeedsContainer
	case name == "cli_workers" && want.Terminals && want.CLIWorkers != "container":
		return ReasonDeskTerminalsOn
	case name == "cli_workers" && want.Browser && workersOff:
		return ReasonBrowserOn
	}
	return ""
}

func missingInstall(name string, want config.Config, installs map[string]Install) Reason {
	turnsOn := name == "agent" && want.Agent || name == "terminals" && want.Terminals || name == "cli_workers" && want.CLIWorkers == "container"
	switch {
	case !turnsOn || installs[name] == InstallReady:
		return ""
	case name == "agent":
		return ReasonAgentUnavailable
	case installs[name] == InstallProxyBlocked:
		return ReasonProxyBlocked
	}
	return ReasonNotInstalled
}
