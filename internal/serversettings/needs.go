package serversettings

import "slices"

func (s *Service) checkNeeds(next map[string]row, writes []write) error {
	switches := []string{"paired_computers", "computer_terminals", "browser"}
	if !slices.ContainsFunc(writes, func(w write) bool { return slices.Contains(switches, w.d.Name) }) {
		return nil
	}
	want := s.host.Clone()
	for _, d := range s.descs {
		if r, ok := next[d.Name]; ok && r.value != nil && slices.Contains(switches, d.Name) && s.live(d) {
			if err := want.Set(d.Flag, *r.value); err != nil {
				return &Error{Setting: d.Name, Kind: KindInvalid, Reason: ReasonRejected}
			}
		}
	}
	for _, w := range writes {
		switch {
		case w.d.Name == "computer_terminals" && want.ComputerTerminals && !want.PairedComputers:
			return &Error{Setting: w.d.Name, Kind: KindInvalid, Reason: ReasonNeedsComputers}
		case w.d.Name == "paired_computers" && want.ComputerTerminals && !want.PairedComputers:
			return &Error{Setting: w.d.Name, Kind: KindInvalid, Reason: ReasonTerminalsOn}
		case w.d.Name == "browser" && want.Browser && want.CLIWorkers == "off":
			return &Error{Setting: w.d.Name, Kind: KindInvalid, Reason: ReasonNeedsCLIWorkers}
		}
	}
	return nil
}
