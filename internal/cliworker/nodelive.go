//go:build linux || darwin

package cliworker

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"taskto.ai/taskto/internal/nodeactivity"
)

func LiveOnNode(state string) ([]nodeactivity.Item, error) {
	records, err := entriesMatching(filepath.Join(state, "cli", ".worker"), recordNamePattern.MatchString)
	if err != nil {
		return nil, err
	}
	boot := bootID()
	var live []nodeactivity.Item
	for _, record := range records {
		pgid, err := readNodeRecord(record, boot)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if pgid <= 1 || !groupExists(pgid) {
			continue
		}
		kind := nodeactivity.Turn
		if strings.HasPrefix(filepath.Base(record), "login-") {
			kind = nodeactivity.SignIn
		}
		live = append(live, nodeactivity.Item{Kind: kind})
	}
	return live, nil
}
