package loadtest

import (
	"os"
	"path/filepath"
	"testing"
)

func fakeBlockDir(t *testing.T, devices map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, flag := range devices {
		queue := filepath.Join(dir, name, "queue")
		if err := os.MkdirAll(queue, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(queue, "rotational"), []byte(flag+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTheDiskKindIgnoresDevicesThatHoldNoData(t *testing.T) {
	cases := map[string]struct {
		devices map[string]string
		want    string
	}{
		"a cloud VM's virtual optical drive": {map[string]string{"sda": "0", "sr0": "1"}, "non_rotational"},
		"loop, ram and zram devices":         {map[string]string{"nvme0n1": "0", "loop0": "1", "ram0": "1", "zram0": "1"}, "non_rotational"},
		"a spinning disk beside an SSD":      {map[string]string{"sda": "0", "sdb": "1"}, "rotational"},
		"only devices that hold no data":     {map[string]string{"sr0": "1", "loop3": "1"}, unknown},
		"no block devices":                   {map[string]string{}, unknown},
	}
	for name, c := range cases {
		if got := diskKindIn(fakeBlockDir(t, c.devices)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
