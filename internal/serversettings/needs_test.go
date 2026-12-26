package serversettings

import (
	"context"
	"errors"
	"testing"
)

func provenChange(t *testing.T, w *world, s *Service, changes ...Change) error {
	t.Helper()
	tx, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	_, finish, err := s.ApplyProven(context.Background(), tx, w.op, changes, Proof{})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	finish()
	return nil
}

func wantNamedReason(t *testing.T, err error, setting string, reason Reason) {
	t.Helper()
	wantKind(t, err, KindInvalid)
	var e *Error
	if !errors.As(err, &e) || e.Setting != setting || e.Reason != reason {
		t.Fatalf("refused with %v, want %q %q", err, setting, reason)
	}
}

func TestAFeatureSwitchSaysWhichOtherSwitchItNeeds(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, []string{"-cli-workers", "off"}, nil))
	wantNamedReason(t, provenChange(t, w, s, Set("computer_terminals", "true")), "computer_terminals", ReasonNeedsComputers)
	wantNamedReason(t, provenChange(t, w, s, Set("browser", "true")), "browser", ReasonNeedsCLIWorkers)
	if err := provenChange(t, w, s, Set("computer_terminals", "true"), Set("paired_computers", "true")); err != nil {
		t.Fatalf("both together: %v", err)
	}
	wantNamedReason(t, provenChange(t, w, s, Set("paired_computers", "false")), "paired_computers", ReasonTerminalsOn)
	wantNamedReason(t, provenChange(t, w, s, Clear("paired_computers")), "paired_computers", ReasonTerminalsOn)
	if err := provenChange(t, w, s, Clear("paired_computers"), Clear("computer_terminals")); err != nil {
		t.Fatalf("both off together: %v", err)
	}
}

func TestAFeatureSwitchNeedsThePasswordAndIsUsedFromTheNextStart(t *testing.T) {
	w := newWorld(t)
	cfg := host(t, []string{"-cli-workers", "local"}, nil)
	s := w.production(cfg)
	if _, err := s.Overlay(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantKind(t, s.Update(context.Background(), w.op, []Change{Set("paired_computers", "true")}), KindProof)
	if err := provenChange(t, w, s, Set("paired_computers", "true"), Set("browser", "true")); err != nil {
		t.Fatal(err)
	}
	if got := find(t, s, "paired_computers"); got.Value != "true" || !got.PendingRestart {
		t.Fatalf("before the restart: %+v", got)
	}
	next := w.production(cfg)
	started, err := next.Overlay(context.Background())
	if err != nil || !started.PairedComputers || !started.Browser || started.ComputerTerminals {
		t.Fatalf("the next start: computers %v, browser %v, terminals %v, %v", started.PairedComputers, started.Browser, started.ComputerTerminals, err)
	}
	if got := find(t, next, "paired_computers"); got.PendingRestart {
		t.Fatalf("after the restart: %+v", got)
	}
}
