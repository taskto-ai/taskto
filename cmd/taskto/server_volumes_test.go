package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type composeMount struct {
	source, target string
	readOnly       bool
}

func (m *composeMount) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		source, target, _ := strings.Cut(n.Value, ":")
		target, options, _ := strings.Cut(target, ":")
		m.readOnly = options == "ro"
		m.source, m.target = source, target
		return nil
	}
	var long struct {
		Type   string `yaml:"type"`
		Source string `yaml:"source"`
		Target string `yaml:"target"`
	}
	if err := n.Decode(&long); err != nil {
		return err
	}
	if long.Type == "volume" {
		m.source = long.Source
	}
	m.target = long.Target
	return nil
}

func serverOnlyVolumes(t *testing.T) []string {
	t.Helper()
	var compose struct {
		Services map[string]struct {
			Volumes []composeMount `yaml:"volumes"`
		} `yaml:"services"`
		Volumes map[string]any `yaml:"volumes"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "compose.yaml")), &compose); err != nil {
		t.Fatal(err)
	}
	named := func(m composeMount) bool {
		_, ok := compose.Volumes[m.source]
		return m.source != "" && ok
	}
	workerShares := map[string]bool{}
	for _, m := range compose.Services["cli-worker"].Volumes {
		if named(m) {
			workerShares[m.source] = true
		}
	}
	var targets []string
	for _, m := range compose.Services["taskto"].Volumes {
		if named(m) && !workerShares[m.source] && !m.readOnly {
			targets = append(targets, m.target)
		}
	}
	slices.Sort(targets)
	return targets
}

func TestEveryVolumeTheServerWritesStartsAsTheServersOwnInEveryImageThatRunsIt(t *testing.T) {
	targets := serverOnlyVolumes(t)
	if !slices.Contains(targets, "/data") || !slices.Contains(targets, "/removals-log") {
		t.Fatalf("the server's own volumes = %v, want /data and /removals-log among them", targets)
	}
	dockerfile := readRepoFile(t, "Dockerfile")
	server := dockerfile[strings.LastIndex(dockerfile, "\nFROM "):]
	images := map[string]string{
		"deploy/install-start-test.sh":  readRepoFile(t, "deploy/install-start-test.sh"),
		"deploy/worker-network-test.sh": readRepoFile(t, "deploy/worker-network-test.sh"),
	}
	for _, target := range targets {
		dir := regexp.QuoteMeta(target)
		if !regexp.MustCompile(`(?m)^COPY --from=\S+ --chown=65532:65532 --chmod=700 \S+/ ` + dir + `/$`).MatchString(server) {
			t.Errorf("the server's image doesn't make %s the server's (65532), mode 700: a new volume there starts as root's and the server can't write it", target)
		}
		for name, script := range images {
			if !regexp.MustCompile(`mkdir -m 700 [^&\n]*`+dir+`( |$)`).MatchString(script) ||
				!regexp.MustCompile(`chown 65532:65532 [^&\n]*`+dir+`( |$)`).MatchString(script) {
				t.Errorf("%s's server image doesn't make %s the server's, mode 700", name, target)
			}
		}
	}
}

func TestTheBackupJobReadsTheRemovalsLogAndCannotWriteIt(t *testing.T) {
	var compose struct {
		Services map[string]struct {
			Volumes     []any          `yaml:"volumes"`
			Environment map[string]any `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "compose.yaml")), &compose); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"backup", "backup-schedule"} {
		s := compose.Services[name]
		var mounts []string
		for _, v := range s.Volumes {
			if m := fmt.Sprint(v); strings.Contains(m, "removals-log") {
				mounts = append(mounts, m)
			}
		}
		if !slices.Equal(mounts, []string{"removals-log:/removals-log:ro"}) {
			t.Errorf("%s mounts the removals log as %v, want it once, read-only", name, mounts)
		}
		if got := s.Environment["TASKTO_REMOVALS_LOG_DIR"]; got != "/removals-log" {
			t.Errorf("%s is told the removals log is at %q", name, got)
		}
	}
	dockerfile := readRepoFile(t, "Dockerfile")
	image := dockerfile[strings.Index(dockerfile, " AS backup\n"):]
	if end := strings.Index(image, "\nFROM "); end > 0 {
		image = image[:end]
	}
	if !regexp.MustCompile(`(?m)^COPY --from=\S+ --chown=65532:65532 --chmod=700 \S+/ /removals-log/$`).MatchString(image) {
		t.Error("the backup image doesn't make /removals-log the server's (65532), mode 700: a backup that runs first would make the volume root's, and the server couldn't write it")
	}
}
