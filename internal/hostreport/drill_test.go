package hostreport

import (
	"strings"
	"testing"
	"time"
)

const drillPassed = `{"version":1,"collected":"2026-12-10T03:00:00Z","result":"passed","snapshot_age_seconds":3600,"fetch_ms":1200,"restore_ms":30000,"verify_ms":4000,"healthy_ms":9000,"bytes":123456789}` + "\n"

var drillCollected = time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)

func TestAPassedDrillIsReadWithEveryFieldTyped(t *testing.T) {
	d, err := ParseDrill([]byte(drillPassed))
	if err != nil {
		t.Fatal(err)
	}
	if !d.Collected.Equal(drillCollected) || d.Result != DrillPassed {
		t.Fatalf("%+v", d)
	}
	for name, got := range map[string]*int64{"age": d.SnapshotAgeSeconds, "fetch": d.FetchMS, "restore": d.RestoreMS, "verify": d.VerifyMS, "healthy": d.HealthyMS, "bytes": d.Bytes} {
		if got == nil {
			t.Errorf("%s was not read", name)
		}
	}
	if total, known := d.TotalMS(); !known || total != 44200 {
		t.Errorf("total %d %v", total, known)
	}
}

func TestAFailedDrillKeepsOnlyTheStepsItReached(t *testing.T) {
	d, err := ParseDrill([]byte(`{"version":1,"collected":"2026-12-10T03:00:00Z","result":"restore_failed","snapshot_age_seconds":10,"fetch_ms":5}`))
	if err != nil {
		t.Fatal(err)
	}
	if d.Result != DrillRestoreFailed || d.RestoreMS != nil || d.VerifyMS != nil || d.HealthyMS != nil || d.Bytes != nil {
		t.Fatalf("a step that did not run was invented: %+v", d)
	}
	if total, known := d.TotalMS(); !known || total != 5 {
		t.Errorf("total %d %v", total, known)
	}
	none, err := ParseDrill([]byte(`{"version":1,"collected":"2026-12-10T03:00:00Z","result":"no_snapshot"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, known := none.TotalMS(); known {
		t.Error("a drill that ran no step has a duration")
	}
}

func TestEveryResultCodeOfTheClosedListIsReadAndNoOtherIs(t *testing.T) {
	for _, code := range []string{"no_snapshot", "restore_failed", "verify_failed", "not_healthy", "no_owner", "cleanup_failed", "interrupted"} {
		if _, err := ParseDrill([]byte(`{"version":1,"collected":"2026-12-10T03:00:00Z","result":"` + code + `"}`)); err != nil {
			t.Errorf("%s: %v", code, err)
		}
	}
	for _, code := range []string{"", "ok", "Passed", "passed ", "failed", "/var/lib/secret"} {
		if _, err := ParseDrill([]byte(`{"version":1,"collected":"2026-12-10T03:00:00Z","result":"` + code + `"}`)); err == nil {
			t.Errorf("%q was accepted", code)
		}
	}
}

func TestAPassedDrillWithAStepMissingIsInvalid(t *testing.T) {
	for _, field := range []string{"snapshot_age_seconds", "fetch_ms", "restore_ms", "verify_ms", "healthy_ms", "bytes"} {
		var parts []string
		for _, kv := range strings.Split(strings.Trim(strings.TrimSpace(drillPassed), "{}"), ",") {
			if !strings.HasPrefix(kv, `"`+field+`"`) {
				parts = append(parts, kv)
			}
		}
		if _, err := ParseDrill([]byte("{" + strings.Join(parts, ",") + "}")); err == nil {
			t.Errorf("a pass without %s was accepted", field)
		}
	}
}

func TestADrillThatBreaksTheFormatIsRefusedAsAWhole(t *testing.T) {
	cases := map[string]string{
		"empty":               ``,
		"not an object":       `[]`,
		"trailing text":       drillPassed + `{}`,
		"no version":          strings.Replace(drillPassed, `"version":1,`, ``, 1),
		"another version":     strings.Replace(drillPassed, `"version":1`, `"version":2`, 1),
		"no time":             strings.Replace(drillPassed, `"collected":"2026-12-10T03:00:00Z",`, ``, 1),
		"no result":           strings.Replace(drillPassed, `"result":"passed",`, ``, 1),
		"an unknown field":    strings.Replace(drillPassed, `"version":1`, `"version":1,"snapshot":"abc123"`, 1),
		"a repeated field":    strings.Replace(drillPassed, `"version":1`, `"version":1,"bytes":1`, 1),
		"a fraction":          strings.Replace(drillPassed, `"fetch_ms":1200`, `"fetch_ms":1.5`, 1),
		"an exponent":         strings.Replace(drillPassed, `"fetch_ms":1200`, `"fetch_ms":1e3`, 1),
		"a leading zero":      strings.Replace(drillPassed, `"fetch_ms":1200`, `"fetch_ms":01200`, 1),
		"a negative":          strings.Replace(drillPassed, `"fetch_ms":1200`, `"fetch_ms":-1`, 1),
		"a string number":     strings.Replace(drillPassed, `"fetch_ms":1200`, `"fetch_ms":"1200"`, 1),
		"a null":              strings.Replace(drillPassed, `"fetch_ms":1200`, `"fetch_ms":null`, 1),
		"over the largest":    strings.Replace(drillPassed, `"fetch_ms":1200`, `"fetch_ms":9007199254740992`, 1),
		"a result that isn't": strings.Replace(drillPassed, `"passed"`, `5`, 1),
		"a time with offset":  strings.Replace(drillPassed, `03:00:00Z`, `03:00:00+00:00`, 1),
		"over the cap":        strings.Replace(drillPassed, `"version":1`, `"version":1`+strings.Repeat(" ", MaxBytes), 1),
	}
	for name, body := range cases {
		if _, err := ParseDrill([]byte(body)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestTheLargestDurationsAddUpWithoutOverflow(t *testing.T) {
	body := strings.NewReplacer(`"fetch_ms":1200`, `"fetch_ms":9007199254740991`, `"restore_ms":30000`, `"restore_ms":9007199254740991`, `"verify_ms":4000`, `"verify_ms":9007199254740991`, `"healthy_ms":9000`, `"healthy_ms":9007199254740991`).Replace(drillPassed)
	d, err := ParseDrill([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if total, _ := d.TotalMS(); total != 4*9007199254740991 {
		t.Fatalf("%d", total)
	}
}

func TestADrillIsStaleAfterFortyFiveDaysAndInvalidFromTheFuture(t *testing.T) {
	d, err := ParseDrill([]byte(drillPassed))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		now  time.Time
		want State
		keep bool
	}{
		"minutes old":        {drillCollected.Add(time.Minute), StateCurrent, true},
		"a month old":        {drillCollected.Add(30 * 24 * time.Hour), StateCurrent, true},
		"exactly the limit":  {drillCollected.Add(DrillStaleAfter), StateCurrent, true},
		"past the limit":     {drillCollected.Add(DrillStaleAfter + time.Second), StateStale, true},
		"slightly ahead":     {drillCollected.Add(-MaxClockAhead), StateCurrent, true},
		"too far ahead":      {drillCollected.Add(-MaxClockAhead - time.Second), StateInvalid, false},
		"a year old":         {drillCollected.Add(365 * 24 * time.Hour), StateStale, true},
		"the moment itself":  {drillCollected, StateCurrent, true},
		"an hour in advance": {drillCollected.Add(-time.Hour), StateInvalid, false},
	} {
		got := ClassifyDrill(d, c.now)
		if got.State != c.want || (got.Drill != nil) != c.keep {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
