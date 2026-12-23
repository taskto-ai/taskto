//go:build unix

package cliworker_test

import (
	"errors"
	"io"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestAnIdleOnlyRequestLeavesTheFolderOfARunningTurn(t *testing.T) {
	f := newFiles(t)
	f.h.user(t, 1, cliworker.Codex, clitest.Scenario{SleepMS: 60_000}, true)
	f.put(t, nil, map[string]string{"Team/a.md": "a"})
	lim := cliworker.DefaultFileLimits()
	for name, api := range map[string]filesAPI{"worker": f.h.w, "remote": serve(t, f.h)} {
		t.Run(name, func(t *testing.T) {
			idle := acct(1)
			idle.CopyIdle = true
			turn, _, err := f.h.w.Start(spec("idle-"+name, 1, cliworker.Codex, "hi"))
			if err != nil {
				t.Fatal(err)
			}
			if err := api.FilesCollect(t.Context(), idle, conv, lim, nil, io.Discard); !errors.Is(err, cliworker.ErrBusy) {
				t.Errorf("collect = %v", err)
			}
			if _, err := api.FilesRemove(t.Context(), idle, conv); !errors.Is(err, cliworker.ErrBusy) {
				t.Errorf("remove = %v", err)
			}
			if err := api.FilesCollect(t.Context(), idle, conv+1, lim, nil, io.Discard); !errors.Is(err, cliworker.ErrFilesMissing) {
				t.Errorf("another conversation = %v", err)
			}
			if err := api.FilesCollect(t.Context(), acct(1), conv, lim, nil, io.Discard); err != nil {
				t.Errorf("a request that is not idle only = %v", err)
			}
			f.h.w.Stop("idle-" + name)
			waitDone(t, turn, 10*time.Second)
			eventually(t, "the folder stayed busy after its turn", func() bool {
				return api.FilesCollect(t.Context(), idle, conv, lim, nil, io.Discard) == nil
			})
		})
	}
}
