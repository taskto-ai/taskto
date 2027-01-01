package cliworker

import (
	"slices"
	"testing"
)

func TestATurnWithoutItsOwnerHasNoWebToolAndAnOrdinaryOneIsLeftAlone(t *testing.T) {
	for _, tt := range []struct {
		cli         CLI
		flag, value string
	}{
		{Claude, "--disallowedTools", "WebFetch,WebSearch"},
		{Codex, "-c", `web_search="disabled"`},
	} {
		for _, resume := range []bool{false, true} {
			spec := effortSpec(tt.cli, EffortHigh, resume)
			ordinary := turnCommand(spec).args
			if slices.Contains(ordinary, tt.value) {
				t.Errorf("%s resume=%v: an ordinary turn lost its web tools: %q", tt.cli, resume, ordinary)
			}
			spec.AwaitsStart = true
			args := turnCommand(spec).args
			i := slices.Index(args, tt.value)
			if i < 1 || args[i-1] != tt.flag {
				t.Errorf("%s resume=%v: a turn without its owner keeps its web tools: %q", tt.cli, resume, args)
				continue
			}
			if r := slices.Index(args, "resume"); tt.cli == Codex && resume && r < i {
				t.Errorf("the setting comes after resume: %q", args)
			}
			if !slices.Equal(slices.Delete(args, i-1, i+1), ordinary) {
				t.Errorf("%s resume=%v: more than the web tools changed: %q", tt.cli, resume, args)
			}
		}
	}
}
