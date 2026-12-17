package cliworker

import (
	"encoding/json"
	"testing"
)

func TestWindowsPolicyAsksForAPathOutsideTheFolderOnTheSameVolumeAndOnAnother(t *testing.T) {
	const dir = `C:\work\c1`
	for path, want := range map[string]bool{
		`C:\work\c1`:               true,
		`C:\work\c1\a.txt`:         true,
		`C:\WORK\C1\sub\a.txt`:     true,
		`c:\work\c1\sub\..\a.txt`:  true,
		`C:\work\c10\a.txt`:        false,
		`C:\work\a.txt`:            false,
		`C:\work`:                  false,
		`C:\work\c1\..\a.txt`:      false,
		`C:\work\c1\..\..\a.txt`:   false,
		`C:\a.txt`:                 false,
		`D:\work\c1\a.txt`:         false,
		`\\server\share\work\c1\a`: false,
		`..\c2\a.txt`:              false,
		`..\..\a.txt`:              false,
		`sub\a.txt`:                true,
		`\work\c1\a.txt`:           false,
		`C:a.txt`:                  false,
	} {
		input, err := json.Marshal(map[string]string{"file_path": path})
		if err != nil {
			t.Fatal(err)
		}
		if got := readOnly("Read", input, dir); got != want {
			t.Errorf("a read of %q is allowed = %v, want %v", path, got, want)
		}
	}
}

func TestWindowsWithinComparesPathComponents(t *testing.T) {
	for _, tc := range []struct {
		path, dir string
		want      bool
	}{
		{`C:\work\c1`, `C:\work\c1`, true},
		{`C:\work\c1\x`, `C:\work\c1`, true},
		{`C:\work\c1x`, `C:\work\c1`, false},
		{`C:\work\x`, `C:\work\c1`, false},
		{`D:\work\c1`, `C:\work\c1`, false},
		{`\\h\s\c1`, `C:\work\c1`, false},
	} {
		if got := within(tc.path, tc.dir); got != tc.want {
			t.Errorf("within(%q, %q) = %v, want %v", tc.path, tc.dir, got, tc.want)
		}
	}
}
