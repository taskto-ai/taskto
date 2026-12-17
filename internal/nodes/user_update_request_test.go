package nodes

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/nodes/update"
)

func TestAnUpdateRequestWaitsWhileTheProgramIsBusyAndIsClearedOnceDecided(t *testing.T) {
	errBusy := errors.New("busy")
	errBroken := errors.New("broken")
	for name, tc := range map[string]struct {
		open        error
		wantCleared bool
		wantReports int
	}{
		"busy":   {errBusy, false, 0},
		"broken": {errBroken, true, 1},
	} {
		t.Run(name, func(t *testing.T) {
			kit := newReleaseKit(t, "v1.2.4", "new", true)
			var reports []string
			cleared := 0
			u := &nodeUpdater{
				running: "v1.2.3",
				request: func() (updateRequest, bool, error) { return updateRequest{Version: "v1.2.4"}, true, nil },
				clear:   func() { cleared++ },
				lock:    func() (func(), error) { return func() {}, nil },
				source:  func() (update.Source, error) { return kit.source, nil },
				inCopy:  func() bool { return true },
				program: func() (updateTarget, error) { return nil, tc.open },
				busy:    func(err error) bool { return errors.Is(err, errBusy) },
				report:  func(line string) { reports = append(reports, line) },
			}
			if u.serveRequest(context.Background()) {
				t.Fatal("installed without a program")
			}
			if (cleared == 1) != tc.wantCleared {
				t.Errorf("cleared %d times, want cleared = %v", cleared, tc.wantCleared)
			}
			if len(reports) != tc.wantReports {
				t.Errorf("reports = %v", reports)
			}
		})
	}
}
