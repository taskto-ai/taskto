//go:build linux || darwin || windows

package nodes

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodereport"
)

func TestASignInStateIsUnknownUnlessItWasSeen(t *testing.T) {
	broken := errors.New("someone@example.com can't be asked")
	for name, tc := range map[string]struct {
		installed bool
		answers   map[int]bool
		fails     map[int]bool
		want      string
	}{
		"not installed":                      {false, map[int]bool{1: true}, nil, nodereport.Unknown},
		"no account":                         {true, nil, nil, nodereport.SignedOut},
		"the first":                          {true, map[int]bool{1: true}, nil, nodereport.SignedIn},
		"the last":                           {true, map[int]bool{cliworker.MaxSignInAccount: true}, nil, nodereport.SignedIn},
		"one fails, none is signed in":       {true, nil, map[int]bool{2: true}, nodereport.Unknown},
		"one fails and a later one is in":    {true, map[int]bool{3: true}, map[int]bool{2: true}, nodereport.SignedIn},
		"an answer that comes with an error": {true, map[int]bool{2: true}, map[int]bool{2: true}, nodereport.Unknown},
	} {
		report := signInsOf(t.Context(), func(cliworker.CLI) bool { return tc.installed }, func(_ context.Context, _ cliworker.CLI, number int) (bool, error) {
			if tc.fails[number] {
				return tc.answers[number], broken
			}
			return tc.answers[number], nil
		})
		if len(report.CLIs) != len(cliworker.CLIs) {
			t.Fatalf("%s: %+v", name, report)
		}
		for i, cli := range report.CLIs {
			if cli != (nodereport.SignIn{CLI: string(cliworker.CLIs[i]), Installed: tc.installed, State: tc.want}) {
				t.Errorf("%s: %+v, want %s", name, cli, tc.want)
			}
		}
	}
}
