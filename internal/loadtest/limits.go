package loadtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const LimitsFormat = 1

const (
	CodeLimitsInvalid      = "limits_invalid"
	CodeResultsFormat      = "results_format"
	CodeServerNotStarted   = "server_not_started"
	CodeScenarioMissing    = "scenario_missing"
	CodeScenarioFailed     = "scenario_failed"
	CodeIsolationNotRun    = "isolation_not_run"
	CodeIsolationSucceeded = "isolation_probe_succeeded"
	CodeIsolationUnexpect  = "isolation_unexpected"
	CodeSearchNotRun       = "search_not_run"
	CodeSearchRemovalSkip  = "search_removal_not_run"
	CodeStreamsMissing     = "streams_missing"
	CodeStreamCheckFailed  = "stream_check_failed"
	CodeRestartsMissing    = "restarts_missing"
	CodeRestartNotBack     = "restart_not_recovered"
	CodeTurnLost           = "turn_lost"
	CodeTurnDoubled        = "turn_doubled"
	CodeEventLost          = "event_lost"
	CodeEventDoubled       = "event_doubled"
	CodeBusyNotMeasured    = "busy_not_measured"
	CodeBusyReturned       = "busy_after_timeout"
	CodeNoOperations       = "no_operations"
	CodeErrorRate          = "error_rate_exceeded"
	CodeP99NotMeasured     = "p99_not_measured"
	CodeP99Exceeded        = "p99_exceeded"

	CodeRecoveryNotRun       = "recovery_not_run"
	CodeRecoveryFailed       = "recovery_failed"
	CodeRecoveryNoHardware   = "recovery_hardware_missing"
	CodeRecoveryDataTooSmall = "recovery_data_too_small"
	CodeRecoveryBackupSlow   = "recovery_backup_slow"
	CodeRecoveryRestoreSlow  = "recovery_restore_slow"
	CodeRecoveryHealthySlow  = "recovery_healthy_slow"
)

type Limits struct {
	Format            int              `json:"format"`
	Provisional       bool             `json:"provisional"`
	RequiredScenarios []string         `json:"required_scenarios"`
	RequireStreams    bool             `json:"require_streams"`
	RequiredRestarts  []string         `json:"required_restarts"`
	MaxErrorRate      *float64         `json:"max_error_rate"`
	MaxP99US          map[string]int64 `json:"max_p99_us"`
	Recovery          *RecoveryLimits  `json:"recovery,omitempty"`
}

type RecoveryLimits struct {
	MinDataBytes int64 `json:"min_data_bytes"`
	MaxBackupMS  int64 `json:"max_backup_ms"`
	MaxRestoreMS int64 `json:"max_restore_ms"`
	MaxHealthyMS int64 `json:"max_healthy_ms"`
}

type Violation struct {
	Code   string
	Detail string
}

func (v Violation) String() string {
	if v.Detail == "" {
		return v.Code
	}
	return v.Code + " " + v.Detail
}

var ErrLimitsInvalid = errors.New("the limits file is not valid")

func (l Limits) Validate() error {
	switch {
	case l.Format != LimitsFormat:
		return fmt.Errorf("%w: format must be %d", ErrLimitsInvalid, LimitsFormat)
	case len(l.RequiredScenarios) == 0:
		return fmt.Errorf("%w: required_scenarios is empty", ErrLimitsInvalid)
	case l.MaxErrorRate == nil || *l.MaxErrorRate < 0 || *l.MaxErrorRate > 1:
		return fmt.Errorf("%w: max_error_rate must be a number from 0 to 1", ErrLimitsInvalid)
	case len(l.RequiredRestarts) == 0 || slices.ContainsFunc(l.RequiredRestarts, func(r string) bool { return r != "term" && r != "kill" }):
		return fmt.Errorf("%w: required_restarts lists term, kill or both", ErrLimitsInvalid)
	case len(l.MaxP99US) == 0:
		return fmt.Errorf("%w: max_p99_us is empty", ErrLimitsInvalid)
	}
	if r := l.Recovery; r != nil && (r.MinDataBytes <= 0 || r.MaxBackupMS <= 0 || r.MaxRestoreMS <= 0 || r.MaxHealthyMS <= 0) {
		return fmt.Errorf("%w: recovery needs positive min_data_bytes, max_backup_ms, max_restore_ms and max_healthy_ms", ErrLimitsInvalid)
	}
	for key, bound := range l.MaxP99US {
		if scenario, op, ok := strings.Cut(key, "/"); !ok || scenario == "" || op == "" || bound <= 0 {
			return fmt.Errorf("%w: max_p99_us needs <scenario>/<op> keys and positive bounds", ErrLimitsInvalid)
		}
	}
	return nil
}

func ParseLimits(raw []byte) (Limits, error) {
	var limits Limits
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&limits); err != nil {
		return Limits{}, fmt.Errorf("%w: %w", ErrLimitsInvalid, err)
	}
	if dec.More() {
		return Limits{}, fmt.Errorf("%w: more than one value", ErrLimitsInvalid)
	}
	return limits, limits.Validate()
}

func ReadLimits(path string) (Limits, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return Limits{}, err
	}
	return ParseLimits(raw)
}

func ReadResults(path string) (*Results, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	var results Results
	if err := json.Unmarshal(raw, &results); err != nil {
		return nil, fmt.Errorf("the results file is not valid JSON: %w", err)
	}
	return &results, nil
}

func scenarioLevels(s ScenarioResult) []LevelResult {
	levels := slices.Clone(s.Levels)
	if s.Chat != nil {
		for _, level := range s.Chat.Levels {
			levels = append(levels, level.LevelResult)
		}
	}
	if s.Search != nil {
		for _, rung := range s.Search.Rungs {
			levels = append(levels, rung.Levels...)
		}
	}
	return levels
}

type limitCheck struct {
	found []Violation
	seen  map[string]bool
}

func (c *limitCheck) add(code, detail string) {
	key := code + " " + detail
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	c.found = append(c.found, Violation{Code: code, Detail: detail})
}

func CheckLimits(results *Results, limits Limits) []Violation {
	c := &limitCheck{seen: map[string]bool{}}
	if err := limits.Validate(); err != nil {
		c.add(CodeLimitsInvalid, "")
		return c.found
	}
	if results == nil {
		c.add(CodeResultsFormat, "")
		return c.found
	}
	if results.Format != ResultsFormat {
		c.add(CodeResultsFormat, "")
	}
	if !results.Server.Started {
		c.add(CodeServerNotStarted, "")
	}
	byName := map[string]ScenarioResult{}
	for _, s := range results.Scenarios {
		byName[s.Name] = s
	}
	for _, name := range limits.RequiredScenarios {
		if _, ok := byName[name]; !ok {
			c.add(CodeScenarioMissing, name)
		}
	}
	c.isolation(results.Isolation)
	for _, s := range results.Scenarios {
		c.scenario(s, limits)
	}
	c.rates(results, limits)
	c.p99(byName, limits)
	return c.found
}

func (c *limitCheck) isolation(i IsolationResult) {
	if i.Attempts == 0 || i.Denied == 0 {
		c.add(CodeIsolationNotRun, "")
	}
	if i.Violations > 0 {
		c.add(CodeIsolationSucceeded, "probe")
	}
	if i.Unexpected > 0 && len(i.UnexpectedCodes) == 0 {
		c.add(CodeIsolationUnexpect, "")
	}
	for _, kind := range slices.Sorted(maps.Keys(i.UnexpectedCodes)) {
		if i.Unexpected > 0 || i.UnexpectedCodes[kind] != 0 {
			c.add(CodeIsolationUnexpect, CleanCode(kind))
		}
	}
}

func (c *limitCheck) scenario(s ScenarioResult, limits Limits) {
	if s.Events != nil {
		c.events(s.Events)
	}
	if s.Search != nil {
		c.search(s.Search)
	}
	if s.Chat != nil {
		c.chat(s.Chat, limits)
	}
}

func (c *limitCheck) events(e *EventsResult) {
	if e.Failure != "" {
		c.add(CodeScenarioFailed, "webhook_events")
	}
	if e.Missing > 0 || e.NotAccepted > 0 {
		c.add(CodeEventLost, "webhook_events")
	}
	if e.Repeated > 0 {
		c.add(CodeEventDoubled, "webhook_events")
	}
}

func (c *limitCheck) search(s *SearchResult) {
	if s.Failure != "" {
		c.add(CodeScenarioFailed, "search_ladder")
	}
	if s.Access.Queries == 0 || len(s.Rungs) == 0 {
		c.add(CodeSearchNotRun, "")
	}
	if s.Access.Violations > 0 || s.Removal.Leaks > 0 {
		c.add(CodeIsolationSucceeded, "search")
	}
	if !s.Removal.Ran {
		c.add(CodeSearchRemovalSkip, "")
	}
}

func (c *limitCheck) chat(chat *ChatResult, limits Limits) {
	if chat.SetupFailure != "" {
		c.add(CodeScenarioFailed, "chat")
	}
	if len(chat.Levels) == 0 {
		c.add(CodeScenarioFailed, "chat")
	}
	for _, level := range chat.Levels {
		switch {
		case level.BusyReturns == nil:
			c.add(CodeBusyNotMeasured, "chat")
		case *level.BusyReturns > 0:
			c.add(CodeBusyReturned, "chat")
		}
	}
	c.streams(chat.Streams, limits.RequireStreams)
	c.restarts(chat.Restarts, limits.RequiredRestarts)
}

func (c *limitCheck) streams(s *StreamsResult, required bool) {
	if s == nil {
		if required {
			c.add(CodeStreamsMissing, "")
		}
		return
	}
	if s.LeakedEvents > 0 {
		c.add(CodeIsolationSucceeded, "stream")
	}
	if len(s.Failures) > 0 || s.CapOpened != streamCap || s.CapCode != "too_many_streams" || !s.CapReopened ||
		!s.LostDuringTurn || !s.LostStreamEnded || !s.LostDenied {
		c.add(CodeStreamCheckFailed, "")
	}
}

func (c *limitCheck) restarts(restarts []RestartResult, required []string) {
	for _, signal := range required {
		if !slices.ContainsFunc(restarts, func(r RestartResult) bool { return r.Signal == signal }) {
			c.add(CodeRestartsMissing, signal)
		}
	}
	for _, r := range restarts {
		if !r.Recovered {
			c.add(CodeRestartNotBack, r.Signal)
		}
		if r.RepeatedTurns > 0 || r.RetryNewSubmission > 0 {
			c.add(CodeTurnDoubled, r.Signal)
		}
		if r.Unanswered > 0 || r.Unsettled > 0 || r.Replied != r.Conversations || r.Conversations == 0 {
			c.add(CodeTurnLost, r.Signal)
		}
	}
}

func (c *limitCheck) rates(results *Results, limits Limits) {
	var count, errs int
	for _, s := range results.Scenarios {
		for _, level := range scenarioLevels(s) {
			for _, op := range level.Ops {
				count += op.Count
				errs += op.Errors
			}
		}
	}
	if count == 0 {
		c.add(CodeNoOperations, "")
		return
	}
	if float64(errs)/float64(count) > *limits.MaxErrorRate {
		c.add(CodeErrorRate, "")
	}
}

func (c *limitCheck) p99(byName map[string]ScenarioResult, limits Limits) {
	keys := make([]string, 0, len(limits.MaxP99US))
	for key := range limits.MaxP99US {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		name, op, _ := strings.Cut(key, "/")
		s, ok := byName[name]
		if !ok {
			c.add(CodeP99NotMeasured, key)
			continue
		}
		measured, worst := false, int64(0)
		for _, level := range scenarioLevels(s) {
			stats, ok := level.Ops[op]
			if !ok || stats.Count == 0 {
				continue
			}
			measured = true
			worst = max(worst, stats.P99US)
		}
		switch {
		case !measured:
			c.add(CodeP99NotMeasured, key)
		case worst > limits.MaxP99US[key]:
			c.add(CodeP99Exceeded, key)
		}
	}
}

func ReadRecoveryResults(path string) (*RecoveryResults, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	var results RecoveryResults
	if err := json.Unmarshal(raw, &results); err != nil {
		return nil, fmt.Errorf("the recovery results file is not valid JSON: %w", err)
	}
	return &results, nil
}

func CheckRecoveryLimits(results *RecoveryResults, limits Limits) []Violation {
	c := &limitCheck{seen: map[string]bool{}}
	if err := limits.Validate(); err != nil || limits.Recovery == nil {
		c.add(CodeLimitsInvalid, "")
		return c.found
	}
	if results == nil || results.Format != RecoveryFormat || results.Skipped != "" || results.Backup == nil || results.Restore == nil || results.Data == nil {
		c.add(CodeRecoveryNotRun, "")
		return c.found
	}
	for _, failure := range results.Failures {
		c.add(CodeRecoveryFailed, failure)
	}
	want := limits.Recovery
	if results.Hardware == nil || results.Hardware.CPU == "" || results.Hardware.CPUs == 0 {
		c.add(CodeRecoveryNoHardware, "")
	}
	if results.Data.Bytes < want.MinDataBytes || results.Data.Documents == 0 || results.Data.Spaces == 0 {
		c.add(CodeRecoveryDataTooSmall, "")
	}
	if results.Backup.WallMS <= 0 || results.Backup.WallMS > want.MaxBackupMS {
		c.add(CodeRecoveryBackupSlow, "")
	}
	if results.Restore.RestoreMS <= 0 || results.Restore.RestoreMS > want.MaxRestoreMS {
		c.add(CodeRecoveryRestoreSlow, "")
	}
	if results.Restore.HealthyMS <= 0 || results.Restore.HealthyMS > want.MaxHealthyMS {
		c.add(CodeRecoveryHealthySlow, "")
	}
	return c.found
}
