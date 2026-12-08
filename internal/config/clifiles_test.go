package config

import (
	"io"
	"testing"
)

func TestTheCLIFilesLimitsComeFromFlagsAndVariablesAndStayInTheirBounds(t *testing.T) {
	cfg := load(t, []string{"-cli-files-max-files", "7000", "-cli-files-max-bytes", "2GiB", "-cli-files-per-person", "50"}, map[string]string{
		"TASKTO_CLI_FILES_MAX_FILE": "10MiB",
		"TASKTO_CLI_FILES_SECONDS":  "900",
	})
	if cfg.CLIFilesMax != 7000 || cfg.CLIFilesBytes != 2<<30 || cfg.CLIFilesPerPerson != 50 || cfg.CLIFilesFile != 10<<20 || cfg.CLIFilesSeconds != 900 {
		t.Fatalf("cfg = %+v", cfg)
	}
	def := load(t, nil, nil)
	if def.CLIFilesMax != 0 || def.CLIFilesBytes != 0 || def.CLIFilesFile != 0 || def.CLIFilesPerPerson != 0 || def.CLIFilesSeconds != 0 {
		t.Fatalf("defaults = %+v, want them left to the server", def)
	}
	for _, bad := range [][]string{
		{"-cli-files-max-files", "0"},
		{"-cli-files-max-files", "7001"},
		{"-cli-files-per-person", "0"},
		{"-cli-files-per-person", "51"},
		{"-cli-files-seconds", "901"},
		{"-cli-files-seconds", "x"},
		{"-cli-files-max-bytes", "0"},
		{"-cli-files-max-file", "-1"},
	} {
		if _, err := Load(bad, env(nil), io.Discard); err == nil {
			t.Fatalf("%v was accepted", bad)
		}
	}
}
