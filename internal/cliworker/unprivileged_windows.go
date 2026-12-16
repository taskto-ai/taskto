package cliworker

import (
	"errors"
	"strings"

	"taskto.ai/taskto/internal/privcheck"
)

func unprivileged(req helperRequest) error {
	if problems := privcheck.CurrentProblems(); len(problems) > 0 && !req.AllowRoot {
		return errors.New("refusing to run an agent's program as an administrator: " + strings.Join(problems, "; ") + " (docs/agent-safety.md)")
	}
	return nil
}
