package hostmetrics

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "proc", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestParseStatCountsBusyAsEverythingButIdleAndIowait(t *testing.T) {
	busy, total, err := ParseStat(fixture(t, "stat"))
	if err != nil {
		t.Fatal(err)
	}
	if total != 4705+150+3120+80000+200+30+70+20 || busy != total-80000-200 {
		t.Fatalf("busy %d total %d", busy, total)
	}
}

func TestParseStatRefusesWhatIsNotTheAggregateLine(t *testing.T) {
	for name, text := range map[string]string{
		"empty":         "",
		"no aggregate":  "cpu0 1 2 3 4 5\n",
		"too few":       "cpu 1 2 3\n",
		"not a number":  "cpu 1 2 x 4 5\n",
		"idle too much": "cpu 1 1 1 99999999999999999999 0\n",
	} {
		if _, _, err := ParseStat(text); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, _, err := ParseStat("cpu  1 2 3 4 5\n"); err != nil {
		t.Errorf("an old kernel with five columns: %v", err)
	}
}

func TestParseMeminfoGivesBytes(t *testing.T) {
	total, available, err := ParseMeminfo(fixture(t, "meminfo"))
	if err != nil {
		t.Fatal(err)
	}
	if total != 16384000*1024 || available != 8192000*1024 {
		t.Fatalf("total %d available %d", total, available)
	}
}

func TestParseMeminfoRefusesWhatCannotBeTrusted(t *testing.T) {
	for name, text := range map[string]string{
		"no available":      "MemTotal: 100 kB\n",
		"no total":          "MemAvailable: 100 kB\n",
		"available > total": "MemTotal: 100 kB\nMemAvailable: 200 kB\n",
		"another unit":      "MemTotal: 100 MB\nMemAvailable: 50 kB\n",
		"overflow":          "MemTotal: 18446744073709551615 kB\nMemAvailable: 1 kB\n",
		"zero total":        "MemTotal: 0 kB\nMemAvailable: 0 kB\n",
	} {
		if _, _, err := ParseMeminfo(text); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParseLoad(t *testing.T) {
	load, err := ParseLoad(fixture(t, "loadavg"))
	if err != nil || load != 0.52 {
		t.Fatalf("load %v, %v", load, err)
	}
	for _, text := range []string{"", "x 1 2", "-1 0 0", "NaN 0 0"} {
		if _, err := ParseLoad(text); err == nil {
			t.Errorf("%q: no error", text)
		}
	}
}

func TestParseNetDevSumsEveryInterfaceButTheLoopback(t *testing.T) {
	rx, tx, err := ParseNetDev(fixture(t, "net/dev"))
	if err != nil {
		t.Fatal(err)
	}
	if rx != 1000000+2000 || tx != 500000+3000 {
		t.Fatalf("rx %d tx %d", rx, tx)
	}
}

func TestParseNetDevWithOnlyTheLoopbackIsZeroNotAnError(t *testing.T) {
	text := "Inter-|   Receive |  Transmit\n face |bytes\n    lo: 5 1 0 0 0 0 0 0 5 1 0 0 0 0 0 0\n"
	rx, tx, err := ParseNetDev(text)
	if err != nil || rx != 0 || tx != 0 {
		t.Fatalf("rx %d tx %d: %v", rx, tx, err)
	}
	if _, _, err := ParseNetDev("eth0: 1 2 3\n"); err == nil {
		t.Error("a short line was accepted")
	}
}

func TestCPUPercentFromTwoReadings(t *testing.T) {
	got, ok := cpuPercent(Reading{CPUBusy: 100, CPUTotal: 1000}, Reading{CPUBusy: 150, CPUTotal: 1200})
	if !ok || math.Abs(got-25) > 1e-9 {
		t.Fatalf("got %v %v", got, ok)
	}
}

func TestACounterThatWentBackwardsGivesNoRate(t *testing.T) {
	if _, ok := cpuPercent(Reading{CPUBusy: 100, CPUTotal: 1000}, Reading{CPUBusy: 50, CPUTotal: 1200}); ok {
		t.Error("cpu busy went backwards")
	}
	if _, ok := cpuPercent(Reading{CPUBusy: 100, CPUTotal: 1000}, Reading{CPUBusy: 100, CPUTotal: 1000}); ok {
		t.Error("no time passed")
	}
	if _, ok := cpuPercent(Reading{CPUBusy: 100, CPUTotal: 1000}, Reading{CPUBusy: 500, CPUTotal: 1100}); ok {
		t.Error("busy grew more than the total")
	}
	if _, ok := perSecond(500, 100, 15); ok {
		t.Error("a network counter that wrapped gave a rate")
	}
	if got, ok := perSecond(100, 400, 15); !ok || got != 20 {
		t.Errorf("rate %v %v", got, ok)
	}
	if _, ok := perSecond(1, 2, 0); ok {
		t.Error("no time passed")
	}
}

func TestReadProcReadsTheFixtureTree(t *testing.T) {
	r, err := ReadProc(filepath.Join("testdata", "proc"))
	if err != nil {
		t.Fatal(err)
	}
	if r.MemTotal != 16384000*1024 || r.Load1 != 0.52 || r.NetRxBytes != 1002000 {
		t.Fatalf("reading %+v", r)
	}
	if _, err := ReadProc(t.TempDir()); err == nil {
		t.Error("an empty root was read")
	}
}

func TestTheRealProcOfThisMachine(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux has /proc")
	}
	r, err := systemReading()
	if err != nil {
		t.Fatal(err)
	}
	if r.MemTotal == 0 || r.CPUTotal == 0 {
		t.Fatalf("reading %+v", r)
	}
}

func TestWhereThereIsNoProcTheReaderIsUnsupported(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("Linux has /proc")
	}
	if _, err := systemReading(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("error %v", err)
	}
}
