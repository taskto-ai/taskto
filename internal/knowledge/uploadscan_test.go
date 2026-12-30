package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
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

func longText() string {
	return strings.Repeat("a line of a script\n", 2*maxPointerSize) + "key = " + secretValue() + "\n"
}

const longTextSecretLine = 2*maxPointerSize + 1

func TestApplyScansAWholeVersionedFileAsAnUploadDoes(t *testing.T) {
	for _, mode := range []secretscan.Mode{secretscan.Block, secretscan.Warn, secretscan.Off} {
		t.Run(string(mode), func(t *testing.T) {
			logs := captureLogs(t)
			s, sp := scanning(t, mode, Options{})
			upload, uploadErr := s.PutFile(ctx, sp, "upload.py", strings.NewReader(longText()), "", alice, "")
			res := apply(t, s, sp, putOp("before.py", "", "fine"), putOp("saved.py", "", longText()), putOp("after.md", "", "fine"))
			wantOutcome(t, res, "before.py", OutcomeSaved)
			wantOutcome(t, res, "after.md", OutcomeSaved)
			if !exists(s, sp, "before.py") || !exists(s, sp, "after.md") {
				t.Fatal("the rest of the save wasn't kept")
			}
			leakCheck(t, logs, res.Files)
			if mode == secretscan.Block {
				wantErr(t, uploadErr, ErrSecretFound)
				wantRefused(t, res, "saved.py", apierr.CodeUploadSecretFound)
				if got := resultFor(t, res, "saved.py").Params; got["kind"] != "aws_access_key" || got["line"] != longTextSecretLine || got["path"] != "saved.py" {
					t.Fatalf("params = %v", got)
				}
				if exists(s, sp, "saved.py") {
					t.Fatal("the refused file was written")
				}
				return
			}
			if uploadErr != nil {
				t.Fatal(uploadErr)
			}
			saved := wantOutcome(t, res, "saved.py", OutcomeSaved)
			if !slices.Equal(saved.Secrets, upload.SecretFindings) {
				t.Fatalf("secrets = %v, an upload reports %v", saved.Secrets, upload.SecretFindings)
			}
			if mode == secretscan.Warn && (len(saved.Secrets) != 1 || saved.Secrets[0].Line != longTextSecretLine) {
				t.Fatalf("secrets = %v", saved.Secrets)
			}
			if got := readText(t, s, sp, "saved.py", ""); got != longText() {
				t.Fatal("the content changed")
			}
		})
	}
}

func TestApplyBlockKeepsTheVersionBeforeOfAVersionedFile(t *testing.T) {
	s, sp := scanning(t, secretscan.Block, Options{})
	apply(t, s, sp, putOp("run.py", "", "clean"))
	res := apply(t, s, sp, putOp("run.py", versionIn(t, s, sp, "run.py"), longText()))
	wantRefused(t, res, "run.py", apierr.CodeUploadSecretFound)
	if got := readText(t, s, sp, "run.py", ""); got != "clean" {
		t.Fatalf("content = %q", got)
	}
}

func TestApplyNeverScansUnversionedFiles(t *testing.T) {
	s, _ := newStore(t, Options{LargeFileSize: 1024, MaxFileSize: 1 << 20})
	asked := 0
	s.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) {
		asked++
		return secretscan.Block, nil
	})
	sp := writable(1)
	res := apply(t, s, sp, putOp("large.csv", "", longText()), putOp("clip.mp4", "", longText()), putOp("small.zip", "", secretValue()))
	for _, name := range []string{"large.csv", "clip.mp4", "small.zip"} {
		wantOutcome(t, res, name, OutcomeSaved)
		must[Result](t)(s.PutFile(ctx, sp, "uploaded-"+name, strings.NewReader(longText()), "", alice, ""))
	}
	if asked != 0 {
		t.Fatalf("the scan was asked for %d times", asked)
	}
}

func TestTheScanReadsAFileOnlyWhenItIsOn(t *testing.T) {
	for mode, want := range map[secretscan.Mode]int{secretscan.Off: 0, secretscan.Warn: 1, secretscan.Block: 1} {
		s, sp := scanning(t, mode, Options{})
		reads := 0
		_, err := s.scanUploadFrom(ctx, sp, "run.py", func() ([]byte, error) {
			reads++
			return []byte("clean"), nil
		})
		if err != nil || reads != want {
			t.Fatalf("%s: reads = %d, want %d, err = %v", mode, reads, want, err)
		}
	}
}

func TestApplyOnBlockRemovesTheOldNameOfARenamedFileThatHoldsASecret(t *testing.T) {
	for _, c := range []struct{ from, to string }{{"old.md", "new.md"}, {"old.py", "new.py"}} {
		t.Run(c.from, func(t *testing.T) {
			s, sp := scanning(t, secretscan.Off, Options{})
			apply(t, s, sp, putOp(c.from, "", longText()))
			version := must[Page](t)(s.List(ctx, sp, "", "", 1)).Docs[0].Version
			s.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) { return secretscan.Block, nil })
			res := apply(t, s, sp, delOp(c.from, version), putOp(c.to, "", longText()))
			wantOutcome(t, res, c.from, OutcomeDeleted)
			wantRefused(t, res, c.to, apierr.CodeUploadSecretFound)
			if left := must[Page](t)(s.List(ctx, sp, "", "", 10)).Docs; len(left) != 0 {
				t.Fatalf("left = %+v", left)
			}
			deleted := must[DeletedDocumentList](t)(s.DeletedDocuments(ctx, sp, "", 10)).Documents
			if len(deleted) != 1 || deleted[0].Path != c.from || !deleted[0].Restorable {
				t.Fatalf("deleted = %+v", deleted)
			}
			if _, err := s.RestoreAbsent(ctx, sp, c.from, deleted[0].Commit, alice, ""); err != nil {
				t.Fatal(err)
			}
			if got := readText(t, s, sp, c.from, ""); got != longText() {
				t.Fatalf("restored = %q", got)
			}
		})
	}
}

func TestApplyFailsAsTheErrorOfReadingTheStagedContent(t *testing.T) {
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	apply(t, s, sp, putOp("old.py", "", "old"))
	version, before := versionIn(t, s, sp, "old.py"), headOf(t, s, sp)
	s.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) {
		staged := must[[]string](t)(filepath.Glob(filepath.Join(sp.Dir(dataDir), tmpDir, "upload-*")))
		if len(staged) != 1 {
			t.Fatalf("staged = %v", staged)
		}
		return secretscan.Block, os.Remove(staged[0])
	})
	_, err := s.Apply(ctx, sp, []Op{delOp("old.py", version), putOp("new.py", "", longText())}, cli, "")
	if !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrSecretFound) {
		t.Fatalf("err = %v", err)
	}
	if headOf(t, s, sp) != before {
		t.Fatal("the space changed")
	}
}

func TestApplyReportsWhatARenamedFileHoldsInWarnMode(t *testing.T) {
	s, sp := scanning(t, secretscan.Warn, Options{})
	apply(t, s, sp, putOp("old.md", "", longText()))
	res := apply(t, s, sp, delOp("old.md", versionIn(t, s, sp, "old.md")), putOp("new.md", "", longText()))
	moved := wantOutcome(t, res, "old.md", OutcomeMoved)
	if moved.To != "new.md" || len(moved.Secrets) != 1 || moved.Secrets[0].Line != longTextSecretLine {
		t.Fatalf("moved = %+v", moved)
	}
}

type upload func(s *Store, sp access.Space, name, content, base string) (Result, error)

func eachUpload(t *testing.T, run func(t *testing.T, send upload)) {
	t.Helper()
	t.Run("Put", func(t *testing.T) {
		run(t, func(s *Store, sp access.Space, name, content, base string) (Result, error) {
			return s.Put(ctx, sp, name, []byte(content), base, alice, "")
		})
	})
	t.Run("PutFile", func(t *testing.T) {
		run(t, func(s *Store, sp access.Space, name, content, base string) (Result, error) {
			return s.PutFile(ctx, sp, name, strings.NewReader(content), base, alice, "")
		})
	})
}

func TestAnUploadKeptOutsideGitIsNotScannedHoweverItIsSent(t *testing.T) {
	eachUpload(t, func(t *testing.T, send upload) {
		for _, mode := range []secretscan.Mode{secretscan.Block, secretscan.Warn} {
			s, sp := scanning(t, mode, Options{LargeFileSize: 1024, MaxFileSize: 1 << 20})
			for name, content := range map[string]string{"a.zip": secretValue(), "a.mp4": secretValue(), "large.csv": longText()} {
				res, err := send(s, sp, name, content, "")
				if err != nil {
					t.Fatalf("%s on %s: %v", name, mode, err)
				}
				if res.Doc.Versioned || res.SecretFindings != nil {
					t.Fatalf("%s on %s: versioned = %v, findings = %v", name, mode, res.Doc.Versioned, res.SecretFindings)
				}
			}
		}
	})
}

func TestAnUploadKeptInGitIsScannedHoweverItIsSent(t *testing.T) {
	eachUpload(t, func(t *testing.T, send upload) {
		for _, name := range []string{"a.md", "a.py", "a.bin"} {
			s, sp := scanning(t, secretscan.Block, Options{})
			_, err := send(s, sp, name, longText(), "")
			wantErr(t, err, ErrSecretFound)
			if exists(s, sp, name) {
				t.Fatalf("%s was written", name)
			}
			s, sp = scanning(t, secretscan.Warn, Options{})
			res := must[Result](t)(send(s, sp, name, longText(), ""))
			if !res.Doc.Versioned || len(res.SecretFindings) != 1 || res.SecretFindings[0].Line != longTextSecretLine {
				t.Fatalf("%s: versioned = %v, findings = %v", name, res.Doc.Versioned, res.SecretFindings)
			}
		}
	})
}

func TestAFileThatComesIntoGitIsScannedHoweverItsVersionBeforeWasKept(t *testing.T) {
	eachUpload(t, func(t *testing.T, send upload) {
		s, sp := scanning(t, secretscan.Block, Options{LargeFileSize: 1024, MaxFileSize: 1 << 20})
		first := must[Result](t)(send(s, sp, "data.csv", longText(), ""))
		if first.Doc.Versioned {
			t.Fatal("the first version is in git")
		}
		_, err := send(s, sp, "data.csv", secretValue(), first.Doc.Version)
		wantErr(t, err, ErrSecretFound)
		if got := versionIn(t, s, sp, "data.csv"); got != first.Doc.Version {
			t.Fatalf("version = %s, want %s", got, first.Doc.Version)
		}
	})
}

func TestALimitChangedDuringTheScanDoesNotChangeWhereTheFileIsKept(t *testing.T) {
	eachUpload(t, func(t *testing.T, send upload) {
		s, _ := newStore(t, Options{})
		s.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) {
			s.SetLimits(Options{LargeFileSize: 1024, MaxFileSize: 1 << 20})
			return secretscan.Warn, nil
		})
		res := must[Result](t)(send(s, writable(1), "data.csv", longText(), ""))
		if !res.Doc.Versioned || len(res.SecretFindings) != 1 {
			t.Fatalf("versioned = %v, findings = %v", res.Doc.Versioned, res.SecretFindings)
		}
	})
}
