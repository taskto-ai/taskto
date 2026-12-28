package clifiles_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/secretscan"
)

func secretValue() string { return "AK" + "IA" + strings.Repeat("Q7", 8) }

func (w *world) uploadScan(mode secretscan.Mode) {
	w.kb.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) { return mode, nil })
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func eventOf(t *testing.T, summary cliworker.FilesSummary) string {
	t.Helper()
	event, err := json.Marshal(cliworker.Event{Type: cliworker.EventFiles, Files: &summary})
	if err != nil {
		t.Fatal(err)
	}
	return string(event)
}

func TestATurnSaysTheKindAndLineOfASecretAndNeverItsText(t *testing.T) {
	for _, c := range []struct {
		mode    secretscan.Mode
		outcome string
		found   []secretscan.Finding
	}{
		{secretscan.Warn, "saved", []secretscan.Finding{{Kind: secretscan.KindAWSAccessKey, Line: 2}, {Kind: secretscan.KindAWSAccessKey, Line: 4}}},
		{secretscan.Block, "refused", []secretscan.Finding{{Kind: secretscan.KindAWSAccessKey, Line: 2}}},
		{secretscan.Off, "saved", nil},
	} {
		t.Run(string(c.mode), func(t *testing.T) {
			logs := captureLogs(t)
			w := newWorld(t, nil)
			w.uploadScan(c.mode)
			w.seed(w.alice, w.team, "Team")
			w.fw.edit(w.conv, "Team/keys.py", "a\nk = "+secretValue()+"\nb\nk = "+secretValue())
			w.fw.edit(w.conv, "Team/clean.md", "fine")
			summary := w.svc.Finish(bg, w.turn())
			got := changeOf(t, summary, "keys.py")
			if got.Outcome != c.outcome || !slices.Equal(got.SecretFindings, c.found) {
				t.Fatalf("change = %+v, want %s with %v", got, c.outcome, c.found)
			}
			if clean := changeOf(t, summary, "clean.md"); clean.SecretFindings != nil {
				t.Fatalf("a clean file was reported: %+v", clean)
			}
			event := eventOf(t, summary)
			if strings.Contains(event, secretValue()) || strings.Contains(logs.String(), secretValue()) {
				t.Fatal("the matched text left the save")
			}
			if strings.Contains(event, "secret_findings") != (c.found != nil) {
				t.Fatalf("event = %s", event)
			}
		})
	}
}

func TestAFilesFindingsAreCapped(t *testing.T) {
	w := newWorld(t, nil)
	w.uploadScan(secretscan.Warn)
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/keys.txt", strings.Repeat(secretValue()+"\n", 9))
	got := changeOf(t, w.svc.Finish(bg, w.turn()), "keys.txt").SecretFindings
	if len(got) != cliworker.MaxSecretFindings || got[0].Line != 1 {
		t.Fatalf("findings = %v", got)
	}
}

func TestAWarnedFileIsNotCutFromALongList(t *testing.T) {
	w := newWorld(t, nil)
	w.uploadScan(secretscan.Warn)
	w.seed(w.alice, w.team, "Team")
	for i := range 205 {
		w.fw.edit(w.conv, fmt.Sprintf("Team/n%03d.md", i), "fine")
	}
	w.fw.edit(w.conv, "Team/z.md", secretValue())
	summary := w.svc.Finish(bg, w.turn())
	if summary.More != 6 || changeOf(t, summary, "z.md").SecretFindings == nil {
		t.Fatalf("more = %d", summary.More)
	}
}

func TestAWarnedFileSavedBetweenTurnsIsNotKeptForALaterTurn(t *testing.T) {
	w := newWorld(t, nil)
	w.uploadScan(secretscan.Warn)
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/keys.md", secretValue())
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
	if got, ok := w.content(w.alice, w.team, "keys.md"); !ok || got != secretValue() {
		t.Fatal("the file wasn't saved")
	}
	if summary := w.prepare().Summary; !summary.Empty() {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestARefusalKeptForTheNextTurnHasNoFindings(t *testing.T) {
	w := newWorld(t, nil)
	w.uploadScan(secretscan.Block)
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/keys.md", secretValue())
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
	got := changeOf(t, w.prepare().Summary, "keys.md")
	if got.Outcome != "refused" || got.Code != "upload_secret_found" || got.SecretFindings != nil {
		t.Fatalf("change = %+v", got)
	}
}
