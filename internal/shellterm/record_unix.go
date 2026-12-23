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

func sweepRecord(dir *os.Root, id string) error {
	info, err := dir.Lstat(id + recordSuffix)
	if err != nil {
		return err
	}
	if info.Size() > recordLimit {
		return nil
	}
	data, err := dir.ReadFile(id + recordSuffix)
	if err != nil {
		return err
	}
	r := parseRecord(data)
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
