//go:build linux || darwin

package shellterm

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
)

const recordLimit = 8 << 10

type record struct {
	Boot        string `json:"boot"`
	Cgroup      string `json:"cgroup"`
	Helper      int    `json:"helper"`
	HelperStart string `json:"helper_start"`
	Shell       int    `json:"shell"`
	ShellStart  string `json:"shell_start"`
}

func parseRecord(data []byte) record {
	var r record
	if json.Unmarshal(data, &r) != nil {
		return record{}
	}
	return r
}

func sameBoot(recorded, now string) bool { return recorded != "" && recorded == now }

func readRecord(dir *os.Root, id string) (record, error) {
	info, err := dir.Lstat(id + recordSuffix)
	if err != nil || info.Size() > recordLimit {
		return record{}, err
	}
	data, err := dir.ReadFile(id + recordSuffix)
	if err != nil {
		return record{}, err
	}
	return parseRecord(data), nil
}

func liveRecord(dir *os.Root, id string) bool {
	r, err := readRecord(dir, id)
	return err == nil && sameBoot(r.Boot, bootID()) && r.Shell > 1 && r.ShellStart != "" && startOf(r.Shell) == r.ShellStart
}

func sweepRecord(dir *os.Root, id string) error {
	r, err := readRecord(dir, id)
	if err != nil {
		return err
	}
	if !sameBoot(r.Boot, bootID()) {
		return nil
	}
	slog.Warn("shellterm: ending a terminal an earlier run left")
	helper := r.Helper
	if helper <= 1 || r.HelperStart == "" || startOf(helper) != r.HelperStart {
		helper = 0
	}
	left := newTree(r.Shell, r.ShellStart, helper)
	left.hangUp()
	return errors.Join(left.kill(), killScope(id, r.Cgroup))
}
