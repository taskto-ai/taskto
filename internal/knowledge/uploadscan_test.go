package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/secretscan"
)

func secretValue() string { return "AK" + "IA" + strings.Repeat("Q7", 8) }

func scanning(t *testing.T, mode secretscan.Mode, opts Options) (*Store, access.Space) {
	t.Helper()
	s, _ := newStore(t, opts)
	s.SetUploadScan(func(_ context.Context, sp access.Space) (secretscan.Mode, error) {
		if sp.WorkspaceID != 1 {
			return secretscan.Off, nil
		}
		return mode, nil
	})
	return s, writable(1)
}

func leakCheck(t *testing.T, logs *bytes.Buffer, parts ...any) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(fmt.Sprint(p), secretValue()) {
			t.Fatalf("the value reached %v", p)
		}
	}
	if strings.Contains(logs.String(), secretValue()) {
		t.Fatal("the value reached a log")
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func TestOffWritesAnythingAndReportsNothing(t *testing.T) {
	s, sp := scanning(t, secretscan.Off, Options{})
	res := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("x\n"+secretValue()), "", alice, ""))
	if res.SecretFindings != nil {
		t.Fatalf("findings = %v", res.SecretFindings)
	}
	if got := readText(t, s, sp, "a.md", ""); !strings.Contains(got, secretValue()) {
		t.Fatal("not kept")
	}
}

func TestWithNoScannerSetNothingIsScanned(t *testing.T) {
	s, _ := newStore(t, Options{})
	res := must[Result](t)(s.Put(ctx, writable(1), "a.md", []byte(secretValue()), "", alice, ""))
	if res.SecretFindings != nil {
		t.Fatalf("findings = %v", res.SecretFindings)
	}
}

func TestWarnKeepsTheContentAndReportsKindAndLineOnly(t *testing.T) {
	logs := captureLogs(t)
	s, sp := scanning(t, secretscan.Warn, Options{})
	res := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("x\ny "+secretValue()+"\n"), "", alice, ""))
	want := []secretscan.Finding{{Kind: secretscan.KindAWSAccessKey, Line: 2}}
	if len(res.SecretFindings) != 1 || res.SecretFindings[0] != want[0] {
		t.Fatalf("findings = %v", res.SecretFindings)
	}
	body, _ := json.Marshal(res)
	leakCheck(t, logs, string(body), res)
	if got := readText(t, s, sp, "a.md", ""); !strings.Contains(got, "y ") {
		t.Fatal("not kept")
	}
	res = must[Result](t)(s.PutFile(ctx, sp, "b.txt", strings.NewReader(secretValue()), "", alice, ""))
	if len(res.SecretFindings) != 1 {
		t.Fatalf("a streamed file: %v", res.SecretFindings)
	}
	res = must[Result](t)(s.Put(ctx, sp, "c.md", []byte("clean"), "", alice, ""))
	if res.SecretFindings != nil {
		t.Fatalf("clean: %v", res.SecretFindings)
	}
}

func TestBlockRefusesWithACodeAndWritesNothing(t *testing.T) {
	logs := captureLogs(t)
	s, sp := scanning(t, secretscan.Block, Options{})
	before, _ := s.Head(ctx, sp)
	_, err := s.Put(ctx, sp, "a.md", []byte("one\n"+secretValue()), "", alice, "")
	wantErr(t, err, ErrSecretFound)
	var coded *codedError
	if !errors.As(err, &coded) || coded.code != apierr.CodeUploadSecretFound || coded.params["kind"] != "aws_access_key" || coded.params["line"] != 2 || coded.params["path"] != "a.md" {
		t.Fatalf("err = %#v", err)
	}
	refusal, ok := classify(err)
	if !ok || refusal.Status != 422 || refusal.Code != apierr.CodeUploadSecretFound {
		t.Fatalf("classified = %v %v", refusal, ok)
	}
	leakCheck(t, logs, err, refusal.Msg, refusal.Params)
	_, err = s.PutFile(ctx, sp, "b.txt", strings.NewReader(secretValue()), "", alice, "")
	wantErr(t, err, ErrSecretFound)
	_, err = s.PutFile(ctx, sp, "c.md", strings.NewReader(secretValue()), "", alice, "")
	wantErr(t, err, ErrSecretFound)
	for _, name := range []string{"a.md", "b.txt", "c.md"} {
		if _, err := s.Read(ctx, sp, name, ""); err == nil {
			t.Fatalf("%s was written", name)
		}
	}
	if after, _ := s.Head(ctx, sp); after != before {
		t.Fatalf("a refused upload made a commit: %s -> %s", before, after)
	}
}

func TestBlockRefusesAnUpdateAndKeepsTheVersionBefore(t *testing.T) {
	s, sp := scanning(t, secretscan.Block, Options{})
	first := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("clean"), "", alice, ""))
	_, err := s.Put(ctx, sp, "a.md", []byte(secretValue()), first.Doc.Version, alice, "")
	wantErr(t, err, ErrSecretFound)
	if got := readText(t, s, sp, "a.md", ""); got != "clean" {
		t.Fatalf("content = %q", got)
	}
}

func TestAnotherWorkspaceIsNotScannedByThisOnesMode(t *testing.T) {
	s, _ := scanning(t, secretscan.Block, Options{})
	other := access.Space{ID: 2, WorkspaceID: 2, Kind: access.Shared, Access: access.Write}
	must[Result](t)(s.Put(ctx, other, "a.md", []byte(secretValue()), "", alice, ""))
}

func TestAnUnreadableModeFailsTheWriteClosed(t *testing.T) {
	s, _ := newStore(t, Options{})
	boom := errors.New("the setting can't be read")
	s.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) { return secretscan.Off, boom })
	if _, err := s.Put(ctx, writable(1), "a.md", []byte("clean"), "", alice, ""); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Read(ctx, writable(1), "a.md", ""); err == nil {
		t.Fatal("written")
	}
}

func TestApplyRefusesOnlyThePathWithASecretInBlockMode(t *testing.T) {
	s, sp := scanning(t, secretscan.Block, Options{})
	res := apply(t, s, sp, putOp("ok.md", "", "fine"), putOp("bad.md", "", "k "+secretValue()), putOp("bad.bin", "", secretValue()))
	wantOutcome(t, res, "ok.md", OutcomeSaved)
	wantRefused(t, res, "bad.md", apierr.CodeUploadSecretFound)
	wantRefused(t, res, "bad.bin", apierr.CodeUploadSecretFound)
	if got := resultFor(t, res, "bad.md").Params; got["kind"] != "aws_access_key" || got["line"] != 1 {
		t.Fatalf("params = %v", got)
	}
	for _, name := range []string{"bad.md", "bad.bin"} {
		if _, err := s.Read(ctx, sp, name, ""); err == nil {
			t.Fatalf("%s was written", name)
		}
	}
}

func TestApplyKeepsAndReportsInWarnMode(t *testing.T) {
	logs := captureLogs(t)
	s, sp := scanning(t, secretscan.Warn, Options{})
	res := apply(t, s, sp, putOp("a.md", "", "p\nq "+secretValue()), putOp("b.md", "", "fine"))
	a := wantOutcome(t, res, "a.md", OutcomeSaved)
	if len(a.Secrets) != 1 || a.Secrets[0].Line != 2 {
		t.Fatalf("secrets = %v", a.Secrets)
	}
	if wantOutcome(t, res, "b.md", OutcomeSaved).Secrets != nil {
		t.Fatal("a clean file was reported")
	}
	leakCheck(t, logs, a.Secrets, res.Files)
}

func TestWhiteboardsAndUnversionedFilesAreNotScanned(t *testing.T) {
	s, sp := scanning(t, secretscan.Block, Options{LargeFileSize: 64, MaxFileSize: 1 << 20})
	big := strings.Repeat("x", 200) + secretValue()
	must[Result](t)(s.PutFile(ctx, sp, "big.mp4", strings.NewReader(big), "", alice, ""))
	board := `{"version":1,"shapes":[{"id":"a","type":"text","x":0,"y":0,"w":10,"h":10,"rotation":0,"color":"blue","text":"` + secretValue() + `"}]}`
	res := must[Result](t)(s.Put(ctx, sp, "x.whiteboard.json", []byte(board), "", alice, ""))
	if res.SecretFindings != nil {
		t.Fatalf("a whiteboard was scanned: %v", res.SecretFindings)
	}
}
