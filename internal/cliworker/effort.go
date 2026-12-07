package cliworker

type Effort string

const (
	EffortLow    Effort = "low"
	EffortMedium Effort = "medium"
	EffortHigh   Effort = "high"
)

func (e Effort) Valid() bool {
	return e == "" || e == EffortLow || e == EffortMedium || e == EffortHigh
}

func (c CLI) SupportsEffort() bool { return c == Claude || c == Codex || c == Grok }

func effortArgs(cli CLI, e Effort) []string {
	if e == "" || !cli.SupportsEffort() {
		return nil
	}
	if cli == Claude || cli == Grok {
		return []string{"--effort", string(e)}
	}
	return []string{"-c", `model_reasoning_effort="` + string(e) + `"`}
}
