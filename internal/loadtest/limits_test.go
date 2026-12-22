package loadtest

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testLimits() Limits {
	rate := 0.02
	return Limits{
		Format:            LimitsFormat,
		Provisional:       true,
		RequiredScenarios: []string{"documents_mix", "chat", "search_ladder"},
		RequireStreams:    true,
		RequiredRestarts:  []string{"term", "kill"},
		MaxErrorRate:      &rate,
		MaxP99US: map[string]int64{
			"documents_mix/read":   1000,
			"chat/completion":      2000,
			"search_ladder/search": 3000,
		},
	}
}

func opStats(count, errs int, p99 int64) OpStats {
	return OpStats{Count: count, Errors: errs, Codes: map[string]int{}, P99US: p99}
}

func passingResults() *Results {
	busy := int64(0)
	return &Results{
		Format: ResultsFormat,
		Server: ServerResult{Started: true},
		Scenarios: []ScenarioResult{
			{Name: "documents_mix", Levels: []LevelResult{{Clients: 1, Ops: map[string]OpStats{"read": opStats(100, 0, 500), "write": opStats(20, 0, 9000)}}}},
			{Name: "chat", Chat: &ChatResult{
				Levels:  []ChatLevel{{LevelResult: LevelResult{Clients: 5, Ops: map[string]OpStats{"completion": opStats(5, 0, 1500)}}, BusyReturns: &busy}},
				Streams: &StreamsResult{CapOpened: 16, CapCode: "too_many_streams", CapReopened: true, LostDuringTurn: true, LostStreamEnded: true, LostDenied: true},
				Restarts: []RestartResult{
					{Signal: "term", Conversations: 25, Replied: 25, Recovered: true},
					{Signal: "kill", Conversations: 25, Replied: 25, Recovered: true},
				},
			}},
			{Name: "search_ladder", Search: &SearchResult{
				Access:  SearchAccess{Queries: 50},
				Removal: SearchRemoval{Ran: true},
				Rungs:   []SearchRung{{Passages: 1000, Levels: []LevelResult{{Clients: 8, Ops: map[string]OpStats{"search": opStats(50, 0, 2500)}}}}},
			}},
		},
		Isolation: IsolationResult{Attempts: 40, Denied: 40},
	}
}

func codesOf(violations []Violation) []string {
	codes := make([]string, 0, len(violations))
	for _, v := range violations {
		codes = append(codes, v.Code)
	}
	return codes
}

func TestAResultsFileInsideTheLimitsPasses(t *testing.T) {
	if got := CheckLimits(passingResults(), testLimits()); len(got) != 0 {
		t.Fatalf("a passing run failed: %v", got)
	}
}

func TestEachBrokenLimitFailsWithItsOwnCode(t *testing.T) {
	cases := map[string]struct {
		change func(*Results)
		code   string
		detail string
	}{
		"another format":            {func(r *Results) { r.Format = 2 }, CodeResultsFormat, ""},
		"no server":                 {func(r *Results) { r.Server.Started = false }, CodeServerNotStarted, ""},
		"a scenario missing":        {func(r *Results) { r.Scenarios = r.Scenarios[:2] }, CodeScenarioMissing, "search_ladder"},
		"a probe succeeded":         {func(r *Results) { r.Isolation.Violations = 1 }, CodeIsolationSucceeded, "probe"},
		"an unexpected probe reply": {func(r *Results) { r.Isolation.Unexpected = 1 }, CodeIsolationUnexpect, ""},
		"no probe attempts":         {func(r *Results) { r.Isolation = IsolationResult{} }, CodeIsolationNotRun, ""},
		"no probe denial":           {func(r *Results) { r.Isolation.Denied = 0 }, CodeIsolationNotRun, ""},
		"a search leak":             {func(r *Results) { r.Scenarios[2].Search.Access.Violations = 1 }, CodeIsolationSucceeded, "search"},
		"a removal leak":            {func(r *Results) { r.Scenarios[2].Search.Removal.Leaks = 1 }, CodeIsolationSucceeded, "search"},
		"a stream leak":             {func(r *Results) { r.Scenarios[1].Chat.Streams.LeakedEvents = 1 }, CodeIsolationSucceeded, "stream"},
		"the removal not run":       {func(r *Results) { r.Scenarios[2].Search.Removal.Ran = false }, CodeSearchRemovalSkip, ""},
		"no search queries":         {func(r *Results) { r.Scenarios[2].Search.Access.Queries = 0 }, CodeSearchNotRun, ""},
		"a search failure":          {func(r *Results) { r.Scenarios[2].Search.Failure = "leak" }, CodeScenarioFailed, "search_ladder"},
		"a chat setup failure":      {func(r *Results) { r.Scenarios[1].Chat.SetupFailure = "provider" }, CodeScenarioFailed, "chat"},
		"no chat levels":            {func(r *Results) { r.Scenarios[1].Chat.Levels = nil }, CodeScenarioFailed, "chat"},
		"a busy return":             {func(r *Results) { n := int64(2); r.Scenarios[1].Chat.Levels[0].BusyReturns = &n }, CodeBusyReturned, "chat"},
		"busy not measured":         {func(r *Results) { r.Scenarios[1].Chat.Levels[0].BusyReturns = nil }, CodeBusyNotMeasured, "chat"},
		"streams missing":           {func(r *Results) { r.Scenarios[1].Chat.Streams = nil }, CodeStreamsMissing, ""},
		"the stream cap broken":     {func(r *Results) { r.Scenarios[1].Chat.Streams.CapOpened = 17 }, CodeStreamCheckFailed, ""},
		"a stream failure":          {func(r *Results) { r.Scenarios[1].Chat.Streams.Failures = []string{"lost"} }, CodeStreamCheckFailed, ""},
		"restarts missing":          {func(r *Results) { r.Scenarios[1].Chat.Restarts = nil }, CodeRestartsMissing, "term"},
		"the kill restart missing":  {func(r *Results) { r.Scenarios[1].Chat.Restarts = r.Scenarios[1].Chat.Restarts[:1] }, CodeRestartsMissing, "kill"},
		"the term restart missing":  {func(r *Results) { r.Scenarios[1].Chat.Restarts = r.Scenarios[1].Chat.Restarts[1:] }, CodeRestartsMissing, "term"},
		"no recovery":               {func(r *Results) { r.Scenarios[1].Chat.Restarts[1].Recovered = false }, CodeRestartNotBack, "kill"},
		"a doubled turn":            {func(r *Results) { r.Scenarios[1].Chat.Restarts[0].RepeatedTurns = 1 }, CodeTurnDoubled, "term"},
		"a retry made a submission": {func(r *Results) { r.Scenarios[1].Chat.Restarts[0].RetryNewSubmission = 1 }, CodeTurnDoubled, "term"},
		"an unanswered turn":        {func(r *Results) { r.Scenarios[1].Chat.Restarts[1].Unanswered = 1 }, CodeTurnLost, "kill"},
		"an unsettled turn":         {func(r *Results) { r.Scenarios[1].Chat.Restarts[1].Unsettled = 1 }, CodeTurnLost, "kill"},
		"fewer replies":             {func(r *Results) { r.Scenarios[1].Chat.Restarts[1].Replied = 24 }, CodeTurnLost, "kill"},
		"a restart of nothing":      {func(r *Results) { r.Scenarios[1].Chat.Restarts[1] = RestartResult{Signal: "kill", Recovered: true} }, CodeTurnLost, "kill"},
		"an event lost": {func(r *Results) {
			r.Scenarios = append(r.Scenarios, ScenarioResult{Name: "webhook_events", Events: &EventsResult{Missing: 1}})
		}, CodeEventLost, "webhook_events"},
		"an event refused": {func(r *Results) {
			r.Scenarios = append(r.Scenarios, ScenarioResult{Name: "webhook_events", Events: &EventsResult{NotAccepted: 1}})
		}, CodeEventLost, "webhook_events"},
		"an event doubled": {func(r *Results) {
			r.Scenarios = append(r.Scenarios, ScenarioResult{Name: "webhook_events", Events: &EventsResult{Repeated: 1}})
		}, CodeEventDoubled, "webhook_events"},
		"an event scenario failure": {func(r *Results) {
			r.Scenarios = append(r.Scenarios, ScenarioResult{Name: "webhook_events", Events: &EventsResult{Failure: "send_timed_out"}})
		}, CodeScenarioFailed, "webhook_events"},
		"errors over the bound": {func(r *Results) { r.Scenarios[0].Levels[0].Ops["read"] = opStats(100, 5, 500) }, CodeErrorRate, ""},
		"a slow read":           {func(r *Results) { r.Scenarios[0].Levels[0].Ops["read"] = opStats(100, 0, 1001) }, CodeP99Exceeded, "documents_mix/read"},
		"a slow chat level":     {func(r *Results) { r.Scenarios[1].Chat.Levels[0].Ops["completion"] = opStats(5, 0, 2001) }, CodeP99Exceeded, "chat/completion"},
		"a slow search rung":    {func(r *Results) { r.Scenarios[2].Search.Rungs[0].Levels[0].Ops["search"] = opStats(50, 0, 3001) }, CodeP99Exceeded, "search_ladder/search"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			results := passingResults()
			c.change(results)
			got := CheckLimits(results, testLimits())
			if !slices.Contains(got, Violation{Code: c.code, Detail: c.detail}) {
				t.Fatalf("want %s %q in %v", c.code, c.detail, got)
			}
		})
	}
}

func TestTheWorstLevelDecidesTheP99(t *testing.T) {
	results := passingResults()
	results.Scenarios[0].Levels = append(results.Scenarios[0].Levels, LevelResult{Clients: 8, Ops: map[string]OpStats{"read": opStats(100, 0, 1001)}})
	if got := codesOf(CheckLimits(results, testLimits())); !slices.Equal(got, []string{CodeP99Exceeded}) {
		t.Fatalf("got %v", got)
	}
}

func TestAnOpThatWasNeverMeasuredIsAFailureNotAPass(t *testing.T) {
	for name, change := range map[string]func(*Results){
		"the op is not in the results":   func(r *Results) { delete(r.Scenarios[0].Levels[0].Ops, "read") },
		"the op has no samples":          func(r *Results) { r.Scenarios[0].Levels[0].Ops["read"] = OpStats{} },
		"the scenario has no levels":     func(r *Results) { r.Scenarios[0].Levels = nil },
		"the search has no rungs":        func(r *Results) { r.Scenarios[2].Search.Rungs = nil },
		"the chat has no level to bound": func(r *Results) { r.Scenarios[1].Chat.Levels[0].Ops = map[string]OpStats{} },
	} {
		t.Run(name, func(t *testing.T) {
			results := passingResults()
			change(results)
			got := CheckLimits(results, testLimits())
			if !slices.ContainsFunc(got, func(v Violation) bool { return v.Code == CodeP99NotMeasured }) {
				t.Fatalf("got %v", got)
			}
		})
	}
}

func TestNoOperationsIsAFailure(t *testing.T) {
	results := passingResults()
	for i := range results.Scenarios {
		results.Scenarios[i].Levels = nil
		if results.Scenarios[i].Chat != nil {
			results.Scenarios[i].Chat.Levels = nil
		}
		if results.Scenarios[i].Search != nil {
			results.Scenarios[i].Search.Rungs = nil
		}
	}
	if got := CheckLimits(results, testLimits()); !slices.Contains(got, Violation{Code: CodeNoOperations}) {
		t.Fatalf("got %v", got)
	}
}

func TestEachUnexpectedKindFailsWithItsKindAsTheDetail(t *testing.T) {
	cases := map[string]struct {
		unexpected int64
		kinds      map[string]int64
		want       []Violation
	}{
		"a timeout":                     {1, map[string]int64{"timeout": 1}, []Violation{{Code: CodeIsolationUnexpect, Detail: "timeout"}}},
		"two kinds":                     {3, map[string]int64{"network": 1, "busy_retry": 2}, []Violation{{Code: CodeIsolationUnexpect, Detail: "busy_retry"}, {Code: CodeIsolationUnexpect, Detail: "network"}}},
		"kinds with no total":           {0, map[string]int64{"http_502": 1}, []Violation{{Code: CodeIsolationUnexpect, Detail: "http_502"}}},
		"a total with no kind":          {1, nil, []Violation{{Code: CodeIsolationUnexpect}}},
		"a kind without a code's shape": {1, map[string]int64{"/home/someone/secret text": 1}, []Violation{{Code: CodeIsolationUnexpect, Detail: "other"}}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			results := passingResults()
			results.Isolation.Unexpected, results.Isolation.UnexpectedCodes = c.unexpected, c.kinds
			if got := CheckLimits(results, testLimits()); !slices.Equal(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestNoUnexpectedKindHidesALeak(t *testing.T) {
	for _, kind := range []string{"timeout", "network", "canceled", "http_502", "busy_retry", "other"} {
		results := passingResults()
		results.Isolation.Violations = 1
		results.Isolation.Unexpected = 1
		results.Isolation.UnexpectedCodes = map[string]int64{kind: 1}
		got := CheckLimits(results, testLimits())
		if !slices.Contains(got, Violation{Code: CodeIsolationSucceeded, Detail: "probe"}) || !slices.Contains(got, Violation{Code: CodeIsolationUnexpect, Detail: kind}) {
			t.Errorf("a leak beside an unexpected %s gave %v", kind, got)
		}
	}
}

func TestAMissingFieldIsAFailureNotAPass(t *testing.T) {
	got := CheckLimits(&Results{}, testLimits())
	for _, code := range []string{CodeResultsFormat, CodeServerNotStarted, CodeScenarioMissing, CodeIsolationNotRun, CodeNoOperations, CodeP99NotMeasured} {
		if !slices.ContainsFunc(got, func(v Violation) bool { return v.Code == code }) {
			t.Errorf("an empty results file lacks %s: %v", code, got)
		}
	}
	if got := CheckLimits(nil, testLimits()); len(got) == 0 {
		t.Error("no results at all passed")
	}
	raw, err := json.Marshal(passingResults())
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"isolation", "scenarios", "server", "format"} {
		cut := map[string]any{}
		for k, v := range tree {
			if k != field {
				cut[k] = v
			}
		}
		path := filepath.Join(t.TempDir(), "results.json")
		data, _ := json.Marshal(cut)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		results, err := ReadResults(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := CheckLimits(results, testLimits()); len(got) == 0 {
			t.Errorf("a results file with no %q passed", field)
		}
	}
}

func TestTheChatLevelWithoutABusyFieldInTheFileFails(t *testing.T) {
	raw, err := json.Marshal(passingResults())
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.Replace(string(raw), `"busy_returns":0`, `"busy_returns":null`, 1)
	if cut == string(raw) {
		t.Fatal("the fixture has no busy_returns to cut")
	}
	path := filepath.Join(t.TempDir(), "results.json")
	if err := os.WriteFile(path, []byte(cut), 0o600); err != nil {
		t.Fatal(err)
	}
	results, err := ReadResults(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := CheckLimits(results, testLimits()); !slices.Contains(got, Violation{Code: CodeBusyNotMeasured, Detail: "chat"}) {
		t.Fatalf("got %v", got)
	}
}

func TestEveryViolationIsReportedOnce(t *testing.T) {
	results := passingResults()
	results.Scenarios[1].Chat.Restarts[0].RepeatedTurns = 1
	results.Scenarios[1].Chat.Restarts[0].RetryNewSubmission = 1
	got := CheckLimits(results, testLimits())
	if len(got) != 1 || got[0].String() != "turn_doubled term" {
		t.Fatalf("got %v", got)
	}
}

func TestLimitsRefuseWhatCouldNotFail(t *testing.T) {
	good := `{"format":1,"provisional":true,"required_scenarios":["a"],"required_restarts":["term"],"max_error_rate":0.1,"max_p99_us":{"a/b":5}}`
	if _, err := ParseLimits([]byte(good)); err != nil {
		t.Fatalf("a valid file: %v", err)
	}
	for name, raw := range map[string]string{
		"not JSON":              `{`,
		"a field nobody knows":  `{"format":1,"required_scenarios":["a"],"required_restarts":["term"],"max_error_rate":0.1,"max_p99_us":{"a/b":5},"max_p98_us":{}}`,
		"another format":        `{"format":2,"required_scenarios":["a"],"required_restarts":["term"],"max_error_rate":0.1,"max_p99_us":{"a/b":5}}`,
		"no restarts":           `{"format":1,"required_scenarios":["a"],"max_error_rate":0.1,"max_p99_us":{"a/b":5}}`,
		"an unknown restart":    `{"format":1,"required_scenarios":["a"],"required_restarts":["hup"],"max_error_rate":0.1,"max_p99_us":{"a/b":5}}`,
		"no scenarios":          `{"format":1,"max_error_rate":0.1,"max_p99_us":{"a/b":5}}`,
		"no error rate":         `{"format":1,"required_scenarios":["a"],"max_p99_us":{"a/b":5}}`,
		"an error rate over 1":  `{"format":1,"required_scenarios":["a"],"max_error_rate":1.5,"max_p99_us":{"a/b":5}}`,
		"a negative error rate": `{"format":1,"required_scenarios":["a"],"max_error_rate":-0.1,"max_p99_us":{"a/b":5}}`,
		"no p99 bounds":         `{"format":1,"required_scenarios":["a"],"required_restarts":["term"],"max_error_rate":0.1}`,
		"a key without an op":   `{"format":1,"required_scenarios":["a"],"required_restarts":["term"],"max_error_rate":0.1,"max_p99_us":{"a":5}}`,
		"a zero bound":          `{"format":1,"required_scenarios":["a"],"required_restarts":["term"],"max_error_rate":0.1,"max_p99_us":{"a/b":0}}`,
		"two values":            good + good,
	} {
		if _, err := ParseLimits([]byte(raw)); !errors.Is(err, ErrLimitsInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := CheckLimits(passingResults(), Limits{}); len(got) != 1 || got[0].Code != "limits_invalid" {
		t.Errorf("an empty limits value passed or reported %v", got)
	}
}

func recoveryLimits() Limits {
	l := testLimits()
	l.Recovery = &RecoveryLimits{MinDataBytes: 1000, MaxBackupMS: 5000, MaxRestoreMS: 4000, MaxHealthyMS: 9000}
	return l
}

func passingRecovery() *RecoveryResults {
	return &RecoveryResults{
		Format:   RecoveryFormat,
		Hardware: &Hardware{CPU: "cpu", CPUs: 4},
		Data:     &BulkCounts{Spaces: 3, Documents: 5, LargeFiles: 9, Cards: 2, Bytes: 2000},
		Backup:   &BackupFigures{WallMS: 4000},
		Restore:  &Recovery{RestoreMS: 3000, HealthyMS: 8000},
		Failures: []string{},
	}
}

func TestARecoveryRunInsideTheLimitsPasses(t *testing.T) {
	if got := CheckRecoveryLimits(passingRecovery(), recoveryLimits()); len(got) != 0 {
		t.Fatalf("a passing recovery run failed: %v", got)
	}
}

func TestEachBrokenRecoveryLimitFailsWithItsOwnCode(t *testing.T) {
	cases := map[string]struct {
		change func(*RecoveryResults)
		code   string
		detail string
	}{
		"no results":         {func(r *RecoveryResults) { *r = RecoveryResults{} }, CodeRecoveryNotRun, ""},
		"skipped":            {func(r *RecoveryResults) { r.Skipped = "restic_missing" }, CodeRecoveryNotRun, ""},
		"no backup figures":  {func(r *RecoveryResults) { r.Backup = nil }, CodeRecoveryNotRun, ""},
		"no restore figures": {func(r *RecoveryResults) { r.Restore = nil }, CodeRecoveryNotRun, ""},
		"another format":     {func(r *RecoveryResults) { r.Format = 2 }, CodeRecoveryNotRun, ""},
		"a failed check":     {func(r *RecoveryResults) { r.Failures = []string{"f2_not_verified"} }, CodeRecoveryFailed, "f2_not_verified"},
		"no hardware":        {func(r *RecoveryResults) { r.Hardware = nil }, CodeRecoveryNoHardware, ""},
		"too little data":    {func(r *RecoveryResults) { r.Data.Bytes = 999 }, CodeRecoveryDataTooSmall, ""},
		"no documents":       {func(r *RecoveryResults) { r.Data.Documents = 0 }, CodeRecoveryDataTooSmall, ""},
		"no spaces":          {func(r *RecoveryResults) { r.Data.Spaces = 0 }, CodeRecoveryDataTooSmall, ""},
		"slow backup":        {func(r *RecoveryResults) { r.Backup.WallMS = 5001 }, CodeRecoveryBackupSlow, ""},
		"backup not timed":   {func(r *RecoveryResults) { r.Backup.WallMS = 0 }, CodeRecoveryBackupSlow, ""},
		"slow restore":       {func(r *RecoveryResults) { r.Restore.RestoreMS = 4001 }, CodeRecoveryRestoreSlow, ""},
		"restore not timed":  {func(r *RecoveryResults) { r.Restore.RestoreMS = 0 }, CodeRecoveryRestoreSlow, ""},
		"slow to healthy":    {func(r *RecoveryResults) { r.Restore.HealthyMS = 9001 }, CodeRecoveryHealthySlow, ""},
		"never healthy":      {func(r *RecoveryResults) { r.Restore.HealthyMS = 0 }, CodeRecoveryHealthySlow, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			results := passingRecovery()
			tc.change(results)
			got := CheckRecoveryLimits(results, recoveryLimits())
			if len(got) != 1 || got[0].Code != tc.code || got[0].Detail != tc.detail {
				t.Fatalf("got %v, want %s %s", got, tc.code, tc.detail)
			}
		})
	}
	if got := CheckRecoveryLimits(nil, recoveryLimits()); !slices.Equal(codesOf(got), []string{CodeRecoveryNotRun}) {
		t.Fatalf("nil results: %v", got)
	}
}

func TestRecoveryLimitsNeedEveryBound(t *testing.T) {
	for name, change := range map[string]func(*RecoveryLimits){
		"data":    func(r *RecoveryLimits) { r.MinDataBytes = 0 },
		"backup":  func(r *RecoveryLimits) { r.MaxBackupMS = 0 },
		"restore": func(r *RecoveryLimits) { r.MaxRestoreMS = -1 },
		"healthy": func(r *RecoveryLimits) { r.MaxHealthyMS = 0 },
	} {
		l := recoveryLimits()
		change(l.Recovery)
		if err := l.Validate(); !errors.Is(err, ErrLimitsInvalid) {
			t.Errorf("%s: %v", name, err)
		}
		if got := CheckRecoveryLimits(passingRecovery(), l); !slices.Equal(codesOf(got), []string{CodeLimitsInvalid}) {
			t.Errorf("%s: %v", name, got)
		}
	}
	if got := CheckRecoveryLimits(passingRecovery(), testLimits()); !slices.Equal(codesOf(got), []string{CodeLimitsInvalid}) {
		t.Errorf("limits with no recovery section: %v", got)
	}
}
