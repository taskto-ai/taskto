package datasource

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/hostmetrics"
)

const operatorID, memberID = 1, 2

func operatorOnly(_ context.Context, userID int64) (bool, error) { return userID == operatorID, nil }

func snapshot() hostmetrics.Snapshot {
	start := time.Date(2026, 11, 29, 10, 58, 0, 0, time.UTC)
	var history []hostmetrics.Sample
	for i := range 12 {
		history = append(history, hostmetrics.Sample{
			At: start.Add(time.Duration(i) * 15 * time.Second), MemUsedBytes: 4 << 30, MemTotalBytes: 16 << 30, Load1: 0.5,
			HasCPU: i > 0, CPUPercent: float64(i * 5), HasNet: i > 0, NetRxPerSec: 1000, NetTxPerSec: 200,
		})
	}
	return hostmetrics.Snapshot{
		Latest: history[11], HasLatest: true, History: history,
		Disk: hostmetrics.Disk{UsedBytes: 30 << 30, TotalBytes: 120 << 30}, HasDisk: true,
	}
}

func hostReader(snap hostmetrics.Snapshot, calls *int) Sources {
	return Sources{}.WithHost(func(context.Context) (hostmetrics.Snapshot, error) {
		*calls++
		return snap, nil
	}, operatorOnly)
}

func allOutputs() []string {
	var names []string
	for name := range hostSpec.Outputs {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func TestTheOperatorReadsTheServersFigures(t *testing.T) {
	var calls int
	got, err := hostReader(snapshot(), &calls).Read(context.Background(), Viewer{Session: true, UserID: operatorID, WorkspaceID: 7}, HostMetrics, allOutputs())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"cpu_percent": 55.0, "memory_used_bytes": uint64(4 << 30), "memory_total_bytes": uint64(16 << 30),
		"disk_used_bytes": uint64(30 << 30), "disk_total_bytes": uint64(120 << 30), "load_1m": 0.5,
		"memory_percent": 25.0, "disk_percent": 25.0, "memory_used_gb": 4.0, "memory_total_gb": 16.0,
		"disk_used_gb": 30.0, "disk_total_gb": 120.0,
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %v, want %v", name, got[name], value)
		}
	}
	for _, name := range []string{"cpu_last_hour", "memory_last_hour", "network_last_hour"} {
		if _, ok := got[name].(map[string]any); !ok {
			t.Errorf("%s = %v, want a series", name, got[name])
		}
	}
}

func TestAMemberAndAnAdminWhoIsNotTheOperatorGetNothingAndTheSamplerIsNotTouched(t *testing.T) {
	var calls int
	s := hostReader(snapshot(), &calls)
	for _, id := range []int64{memberID, 99} {
		_, err := s.Read(context.Background(), Viewer{Session: true, UserID: id, WorkspaceID: 7}, HostMetrics, []string{"cpu_percent"})
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("user %d: error %v", id, err)
		}
	}
	if calls != 0 {
		t.Fatalf("the host was read %d times for people who may not see it", calls)
	}
}

func TestWhoIsTheOperatorIsAskedAgainWhenTheValuesAreReleased(t *testing.T) {
	asks := 0
	s := Sources{}.WithHost(func(context.Context) (hostmetrics.Snapshot, error) { return snapshot(), nil },
		func(context.Context, int64) (bool, error) {
			asks++
			return asks == 1, nil
		})
	if _, err := s.Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, []string{"cpu_percent"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("an operator demoted while the host was read still got values: %v", err)
	}
	if asks != 2 {
		t.Fatalf("asked %d times", asks)
	}
}

func TestAFailingOperatorCheckOrHostIsNotValues(t *testing.T) {
	boom := errors.New("boom")
	failing := Sources{}.WithHost(func(context.Context) (hostmetrics.Snapshot, error) { return snapshot(), nil },
		func(context.Context, int64) (bool, error) { return false, boom })
	if _, err := failing.Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, []string{"cpu_percent"}); err == nil {
		t.Error("a failing operator check gave values")
	}
	noHost := Sources{}.WithHost(func(context.Context) (hostmetrics.Snapshot, error) { return hostmetrics.Snapshot{}, boom }, operatorOnly)
	if _, err := noHost.Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, []string{"cpu_percent"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a failing host: %v", err)
	}
	for name, s := range map[string]Sources{
		"nothing wired":    {},
		"no operator test": {Host: func(context.Context) (hostmetrics.Snapshot, error) { return snapshot(), nil }},
		"no host":          {Operator: operatorOnly},
	} {
		if _, err := s.Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, []string{"cpu_percent"}); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOnlyTheRequestedFiguresLeave(t *testing.T) {
	var calls int
	got, err := hostReader(snapshot(), &calls).Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, []string{"disk_percent", "load_1m"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["disk_percent"] != 25.0 || got["load_1m"] != 0.5 {
		t.Fatalf("got %v", got)
	}
}

func TestWithoutProcOnlyTheDiskIsGiven(t *testing.T) {
	var calls int
	snap := hostmetrics.Snapshot{Disk: hostmetrics.Disk{UsedBytes: 1 << 30, TotalBytes: 4 << 30}, HasDisk: true}
	got, err := hostReader(snap, &calls).Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, allOutputs())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for name := range got {
		names = append(names, name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"disk_percent", "disk_total_bytes", "disk_total_gb", "disk_used_bytes", "disk_used_gb"}) {
		t.Fatalf("figures %v", names)
	}
}

func TestTheFirstReadHasNoCPUUntilThereAreTwoSamples(t *testing.T) {
	var calls int
	snap := snapshot()
	snap.Latest.HasCPU = false
	snap.History = snap.History[:1]
	got, err := hostReader(snap, &calls).Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, allOutputs())
	if err != nil {
		t.Fatal(err)
	}
	if _, present := got["cpu_percent"]; present {
		t.Error("a CPU figure without two samples")
	}
	if got["memory_percent"] != 25.0 {
		t.Errorf("memory_percent = %v", got["memory_percent"])
	}
}

func TestTheSeriesAreOnePointPerMinuteInTheShapeOfAChart(t *testing.T) {
	var calls int
	got, err := hostReader(snapshot(), &calls).Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, allOutputs())
	if err != nil {
		t.Fatal(err)
	}
	cpu := got["cpu_last_hour"].(map[string]any)
	x := cpu["x"].([]map[string]any)
	if len(x) != 3 || x[0]["key"] != "10:58" || x[1]["key"] != "10:59" || x[2]["key"] != "11:00" {
		t.Fatalf("x = %v", x)
	}
	lines := cpu["series"].([]map[string]any)
	values := lines[0]["values"].([]*float64)
	if len(lines) != 1 || lines[0]["key"] != "cpu" || len(values) != 3 {
		t.Fatalf("cpu lines %v", lines)
	}
	if *values[0] != 10 || *values[1] != 27.5 || *values[2] != 47.5 {
		t.Errorf("cpu values %v %v %v, want the means of each minute (the first sample has no rate)", *values[0], *values[1], *values[2])
	}
	network := got["network_last_hour"].(map[string]any)["series"].([]map[string]any)
	if len(network) != 2 || network[0]["key"] != "rx" || network[1]["key"] != "tx" {
		t.Fatalf("network lines %v", network)
	}
	if got["memory_last_hour"].(map[string]any)["series"].([]map[string]any)[0]["values"].([]*float64)[0] == nil {
		t.Error("memory has a gap")
	}
}

func TestAMinuteWithNoRateIsAGapNotAZero(t *testing.T) {
	var calls int
	snap := snapshot()
	snap.History = snap.History[:1]
	got, err := hostReader(snap, &calls).Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, []string{"cpu_last_hour"})
	if err != nil {
		t.Fatal(err)
	}
	values := got["cpu_last_hour"].(map[string]any)["series"].([]map[string]any)[0]["values"].([]*float64)
	if len(values) != 1 || values[0] != nil {
		t.Fatalf("values %v", values)
	}
}

func TestNothingAboutTheHostBeyondTheNumbersIsInTheOutput(t *testing.T) {
	var calls int
	got, err := hostReader(snapshot(), &calls).Read(context.Background(), Viewer{Session: true, UserID: operatorID}, HostMetrics, allOutputs())
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range got {
		if _, known := hostSpec.Outputs[name]; !known {
			t.Errorf("an output %q the kind does not declare", name)
		}
		switch v := value.(type) {
		case float64, uint64:
		case map[string]any:
			for _, line := range v["series"].([]map[string]any) {
				if !slices.Contains([]string{"cpu", "memory", "rx", "tx"}, line["key"].(string)) {
					t.Errorf("%s: a line named %v", name, line["key"])
				}
			}
		default:
			t.Errorf("%s: a %T, which is not a number or a series", name, value)
		}
	}
}

func TestTheKindIsOperatorScopedAndKnown(t *testing.T) {
	spec, ok := Lookup("host_metrics")
	if !ok || spec.Scope != ScopeOperator {
		t.Fatalf("spec %+v, %v", spec, ok)
	}
	if !slices.Contains(Kinds(), "host_metrics") {
		t.Fatalf("kinds %v", Kinds())
	}
}

func TestAViewerWithoutASessionGetsNothingFromASessionOnlyKindAndItsSourceIsNotTouched(t *testing.T) {
	var calls int
	_, err := hostReader(snapshot(), &calls).Read(context.Background(), Viewer{UserID: operatorID, WorkspaceID: 7}, HostMetrics, []string{"cpu_percent"})
	if !errors.Is(err, ErrUnavailable) || calls != 0 {
		t.Fatalf("error %v, host read %d times", err, calls)
	}
	for kind, spec := range Specs() {
		if spec.Scope == ScopeOperator && !spec.SessionOnly {
			t.Errorf("%s is operator scoped and not session only", kind)
		}
	}
}
