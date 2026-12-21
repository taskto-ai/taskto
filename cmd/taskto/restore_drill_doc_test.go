package main

import (
	"regexp"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/hostreport"
)

func TestRestoreDrillDocumentationHasAValidExampleAndEveryField(t *testing.T) {
	t.Parallel()
	doc := readRepoFile(t, "docs/restore-drill-report.md")
	blocks := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindAllStringSubmatch(doc, -1)
	if len(blocks) != 1 {
		t.Fatalf("%d json examples, want one", len(blocks))
	}
	d, err := hostreport.ParseDrill([]byte(blocks[0][1] + "\n"))
	if err != nil || d.Result != hostreport.DrillPassed {
		t.Fatalf("the example: %+v %v", d, err)
	}
	for _, field := range []string{"version", "collected", "result", "snapshot_age_seconds", "fetch_ms", "restore_ms", "verify_ms", "healthy_ms", "bytes"} {
		if !strings.Contains(doc, "| `"+field+"` |") {
			t.Errorf("docs/restore-drill-report.md has no row for %s", field)
		}
	}
	for _, code := range []string{"passed", "no_snapshot", "restore_failed", "verify_failed", "not_healthy", "no_owner", "cleanup_failed", "interrupted"} {
		if !strings.Contains(doc, "`"+code+"`") {
			t.Errorf("docs/restore-drill-report.md doesn't name the result %s", code)
		}
	}
	for _, rule := range []string{"4096 bytes", "9007199254740991", "45 days", "5 minutes", "missing", "invalid", "stale", "read-only"} {
		if !strings.Contains(doc, rule) {
			t.Errorf("docs/restore-drill-report.md doesn't say %q", rule)
		}
	}
}

func TestComposeMountsTheRestoreDrillDirectoryReadOnlyAndOnlyInTheServer(t *testing.T) {
	t.Parallel()
	compose := readRepoFile(t, "compose.yaml")
	if strings.Count(compose, "target: /restore-drill\n        read_only: true\n        bind:\n          create_host_path: true\n") != 1 {
		t.Error("the server doesn't mount the restore drill directory read-only, once, with Docker making it when it is missing")
	}
	if strings.Count(compose, "target: /capacity-report\n        read_only: true\n        bind:\n          create_host_path: true\n") != 1 {
		t.Error("the server doesn't mount the capacity report directory read-only, once, with Docker making it when it is missing")
	}
	if !strings.Contains(compose, "TASKTO_RESTORE_DRILL_DIR: /restore-drill") {
		t.Error("the server isn't told where the restore drill directory is")
	}
	if strings.Count(compose, "TASKTO_RESTORE_DRILL_SOURCE") != 1 {
		t.Error("the restore drill directory is mounted other than once")
	}
}
