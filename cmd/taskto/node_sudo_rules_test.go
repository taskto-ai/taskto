//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes"
)

func TestAPersonReadsTheWholeListBeforeTheyAcceptIt(t *testing.T) {
	mark := strings.Repeat("0a", 32)
	unaccepted := nodereport.SudoRules{State: nodereport.SudoNew, List: mark, Rules: []string{"(root) NOPASSWD: /usr/bin/set-dns Google", "(root) NOPASSWD: /usr/bin/set-theme"}, Defaults: []string{"secure_path=/usr/bin"}, Docker: true, Reasons: []string{}}
	docker := nodereport.SudoRules{State: nodereport.SudoNew, List: mark, Rules: []string{}, Defaults: []string{}, Docker: true, Reasons: []string{}}
	refused := nodereport.SudoRules{State: nodereport.SudoRefused, Rules: []string{}, Defaults: []string{}, Reasons: []string{"NOPASSWD: ALL"}}
	for name, tc := range map[string]struct {
		report   nodereport.SudoRules
		args     string
		answer   string
		terminal error
		accepted string
		fails    bool
	}{
		"yes":                      {report: unaccepted, args: "accept", answer: "accept\n", accepted: mark},
		"the docker group alone":   {report: docker, args: "accept", answer: "accept\n", accepted: mark},
		"another word":             {report: unaccepted, args: "accept", answer: "yes\n", fails: true},
		"no answer":                {report: unaccepted, args: "accept", fails: true},
		"half an answer":           {report: unaccepted, args: "accept", answer: "accept", fails: true},
		"no terminal":              {report: unaccepted, args: "accept", answer: "accept\n", terminal: errors.New("no terminal"), fails: true},
		"only looking":             {report: unaccepted, args: "status", answer: "accept\n"},
		"the app, for one list":    {report: unaccepted, args: "accept --list " + mark, accepted: mark},
		"nothing that is accepted": {report: refused, args: "accept", answer: "accept\n"},
		"no list named":            {report: unaccepted, args: "accept --list", fails: true},
		"everything":               {report: unaccepted, args: "accept --all", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			accepted := ""
			command := sudoRulesCommand{
				in: strings.NewReader(tc.answer), out: &out,
				open:     func() (*nodes.NodeState, error) { return &nodes.NodeState{}, nil },
				report:   func(*nodes.NodeState) (nodereport.SudoRules, error) { return tc.report, nil },
				accept:   func(_ *nodes.NodeState, list string) error { accepted = list; return nil },
				terminal: func() error { return tc.terminal },
			}
			err := command.run(strings.Fields(tc.args))
			if (err != nil) != tc.fails || accepted != tc.accepted {
				t.Fatalf("%v, accepted %q", err, accepted)
			}
			if tc.args != "accept" || tc.terminal != nil {
				return
			}
			for _, line := range append(append(append([]string{}, tc.report.Rules...), tc.report.Defaults...), tc.report.Reasons...) {
				if !strings.Contains(out.String(), "  "+line+"\n") {
					t.Errorf("%q was not shown in %s", line, out.String())
				}
			}
			if strings.Contains(out.String(), "docker group") != tc.report.Docker {
				t.Errorf("the docker group: %s", out.String())
			}
			if tc.report.List != "" && !strings.Contains(out.String(), "restricted mode") {
				t.Errorf("what accepting does was not said: %s", out.String())
			}
			if strings.Contains(out.String(), "commands below") != (len(tc.report.Rules) > 0) {
				t.Errorf("the commands: %s", out.String())
			}
		})
	}
}
