package nodefolders_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodefolders"
)

type steps struct {
	t       *testing.T
	r       *rig
	spec    nodefolders.UploadSpec
	data    []byte
	id      string
	attempt string
}

func newSteps(t *testing.T, r *rig, path string, data []byte) *steps {
	t.Helper()
	sum := sha256.Sum256(data)
	return &steps{t: t, r: r, data: data, attempt: strings.Repeat("d", 32), spec: nodefolders.UploadSpec{Path: path, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}}
}

func (s *steps) base() string { return "/folders/users/7/" + readWriteID + "/uploads" }

func (s *steps) do(req *http.Request) *httptest.ResponseRecorder {
	req.Header.Set(nodefolders.IdentityHeader, identity)
	rec := httptest.NewRecorder()
	s.r.h.ServeHTTP(rec, req)
	return rec
}

func (s *steps) post(path string, body any) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(nodefolders.AttemptHeader, s.attempt)
	return s.do(req)
}

func (s *steps) start() *httptest.ResponseRecorder {
	rec := s.post(s.base(), s.spec)
	if rec.Code == http.StatusOK {
		var state nodefolders.UploadState
		if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
			s.t.Fatal(err)
		}
		s.id = state.ID
	}
	return rec
}

func (s *steps) put() *httptest.ResponseRecorder {
	end := len(s.data) - 1
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, s.base()+"/"+s.id, bytes.NewReader(s.data))
	req.Header.Set("Content-Range", "bytes 0-"+strconv.Itoa(end)+"/"+strconv.Itoa(len(s.data)))
	req.ContentLength = int64(len(s.data))
	return s.do(req)
}

func (s *steps) finish() *httptest.ResponseRecorder { return s.post(s.base()+"/"+s.id+"/finish", nil) }
func (s *steps) commit() *httptest.ResponseRecorder { return s.post(s.base()+"/"+s.id+"/commit", nil) }
func (s *steps) abort() *httptest.ResponseRecorder  { return s.post(s.base()+"/"+s.id+"/abort", nil) }

func (s *steps) ready() {
	s.t.Helper()
	if rec := s.start(); rec.Code != http.StatusOK {
		s.t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if rec := s.put(); rec.Code != http.StatusOK {
		s.t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	if rec := s.finish(); rec.Code != http.StatusOK {
		s.t.Fatalf("finish: %d %s", rec.Code, rec.Body)
	}
}

func (s *steps) code(rec *httptest.ResponseRecorder) string {
	var reply nodefolders.Reply
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return reply.Code
}

func (s *steps) part() string {
	return filepath.Join(s.r.shared, nodefolders.ReservedDir, s.id+".part")
}

func TestAnUploadAreaSwappedForALinkAfterTheStartIsNeverFollowed(t *testing.T) {
	skipWithoutLinks(t)
	r := newRig(t)
	s := newSteps(t, r, "linked.txt", []byte("bytes that must stay"))
	if rec := s.start(); rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	area := filepath.Join(r.shared, nodefolders.ReservedDir)
	r.write(r.outside, "area", strings.Repeat("e", 32))
	copyOf, err := os.ReadFile(filepath.Join(area, "area"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.outside, "area"), copyOf, 0o600); err != nil {
		t.Fatal(err)
	}
	meta, err := os.ReadFile(filepath.Join(area, s.id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.outside, s.id+".json"), meta, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(area); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.outside, area); err != nil {
		t.Fatal(err)
	}
	if rec := s.put(); rec.Code == http.StatusOK {
		t.Fatalf("an append through a link: %d %s", rec.Code, rec.Body)
	}
	if rec := s.finish(); rec.Code == http.StatusOK {
		t.Fatalf("a finish through a link: %d %s", rec.Code, rec.Body)
	}
	if rec := s.commit(); rec.Code == http.StatusOK {
		t.Fatalf("a commit through a link: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(r.outside, s.id+".part")); err == nil {
		t.Fatal("bytes were written behind the link")
	}
	if _, err := os.Stat(filepath.Join(r.shared, "linked.txt")); err == nil {
		t.Fatal("a file was published through the link")
	}
}

func TestAnUploadAreaReplacedByACopyAfterTheStartIsRefused(t *testing.T) {
	r := newRig(t)
	s := newSteps(t, r, "copied.txt", []byte("bytes that must stay"))
	if rec := s.start(); rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	area := filepath.Join(r.shared, nodefolders.ReservedDir)
	moved := filepath.Join(r.base, "moved")
	if err := os.Rename(area, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(area, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"area", s.id + ".json"} {
		data, err := os.ReadFile(filepath.Join(moved, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(area, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if rec := s.put(); rec.Code == http.StatusOK {
		t.Fatalf("an append into a directory that is not the one the upload began in: %d %s", rec.Code, rec.Body)
	}
}

func TestAStagedFileReplacedAfterTheFinishIsNeverPublished(t *testing.T) {
	r := newRig(t)
	s := newSteps(t, r, "swapped.txt", []byte("the declared bytes"))
	s.ready()
	info, err := os.Stat(s.part())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.part(), []byte("other, same size!!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(s.part(), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if rec := s.commit(); rec.Code == http.StatusOK || s.code(rec) != "upload_hash" {
		t.Fatalf("a commit of replaced bytes: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "swapped.txt")); err == nil {
		t.Fatal("replaced bytes were published")
	}
}

func TestAStagedFileReplacedByALinkAfterTheFinishIsNeverPublished(t *testing.T) {
	skipWithoutLinks(t)
	r := newRig(t)
	s := newSteps(t, r, "linkedpart.txt", []byte("the declared bytes"))
	s.ready()
	r.write(r.outside, "secret.txt", "the declared bytes")
	if err := os.Remove(s.part()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(r.outside, "secret.txt"), s.part()); err != nil {
		t.Fatal(err)
	}
	if rec := s.commit(); rec.Code == http.StatusOK {
		t.Fatalf("a commit of a linked part: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "linkedpart.txt")); err == nil {
		t.Fatal("a linked file was published")
	}
}

func TestAnIdenticalStartAfterTheFinishKeepsTheUploadReady(t *testing.T) {
	r := newRig(t)
	s := newSteps(t, r, "again.txt", []byte("the declared bytes"))
	s.ready()
	var state nodefolders.UploadState
	rec := s.start()
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil || rec.Code != http.StatusOK || state.Offset != s.spec.Size {
		t.Fatalf("the second start: %d %s", rec.Code, rec.Body)
	}
	if rec := s.commit(); rec.Code != http.StatusOK {
		t.Fatalf("the commit after a second start: %d %s", rec.Code, rec.Body)
	}
	if got, _ := os.ReadFile(filepath.Join(r.shared, "again.txt")); string(got) != string(s.data) {
		t.Fatalf("the file holds %q", got)
	}
}

func TestACommitAbortedBeforeItPublishesPublishesNothingAndALaterOneDoes(t *testing.T) {
	r := newRig(t)
	s := newSteps(t, r, "aborted.txt", []byte("the declared bytes"))
	s.ready()
	if rec := s.abort(); rec.Code != http.StatusOK {
		t.Fatalf("abort: %d %s", rec.Code, rec.Body)
	}
	if rec := s.commit(); rec.Code == http.StatusOK {
		t.Fatalf("a commit of an aborted attempt: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "aborted.txt")); err == nil {
		t.Fatal("an aborted attempt published")
	}
	s.attempt = strings.Repeat("f", 32)
	if rec := s.commit(); rec.Code != http.StatusOK {
		t.Fatalf("a commit of a new attempt: %d %s", rec.Code, rec.Body)
	}
}

func TestACommitWhoseRequestEndedBeforeItPublishesPublishesNothing(t *testing.T) {
	r := newRig(t)
	s := newSteps(t, r, "ended.txt", []byte("the declared bytes"))
	s.ready()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, s.base()+"/"+s.id+"/commit", nil)
	req.Header.Set(nodefolders.AttemptHeader, s.attempt)
	if rec := s.do(req); rec.Code == http.StatusOK {
		t.Fatalf("a commit of an ended request: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "ended.txt")); err == nil {
		t.Fatal("an ended request published")
	}
}

func TestACommitWithoutAnAttemptIsRefused(t *testing.T) {
	r := newRig(t)
	s := newSteps(t, r, "noattempt.txt", []byte("the declared bytes"))
	s.ready()
	s.attempt = ""
	if rec := s.commit(); rec.Code == http.StatusOK {
		t.Fatalf("a commit with no attempt: %d %s", rec.Code, rec.Body)
	}
}

func TestAnAbortIsRefusedInAReadOnlyFolder(t *testing.T) {
	r := newRig(t)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/folders/users/7/"+readOnlyID+"/uploads/"+strings.Repeat("a", 32)+"/abort", nil)
	req.Header.Set(nodefolders.IdentityHeader, identity)
	req.Header.Set(nodefolders.AttemptHeader, strings.Repeat("a", 32))
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an abort of a read-only folder: %d %s", rec.Code, rec.Body)
	}
}

func partials(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".taskto-") && strings.HasSuffix(e.Name(), ".tmp") {
			found = append(found, e.Name())
		}
	}
	return found
}

func TestWithoutLinksTheFinalNameAppearsOnlyWhole(t *testing.T) {
	r := newRig(t)
	data := bytes.Repeat([]byte("whole "), 1000)
	restoreLink := nodefolders.SetLinkFile(func(*os.Root, string, string) error { return errors.New("no links here") })
	defer restoreLink()
	final := filepath.Join(r.shared, "whole.bin")
	var seenAbsent bool
	var seenSize int64
	restore := nodefolders.SetRenameNew(func(dir *os.File, from, to string) error {
		if _, err := os.Lstat(final); errors.Is(err, fs.ErrNotExist) {
			seenAbsent = true
		}
		if info, err := os.Stat(filepath.Join(dir.Name(), from)); err == nil {
			seenSize = info.Size()
		}
		return os.Rename(filepath.Join(dir.Name(), from), filepath.Join(dir.Name(), to))
	})
	defer restore()
	if _, err := upload(r, readWriteID, "whole.bin", data, false); err != nil {
		t.Fatal(err)
	}
	if !seenAbsent || seenSize != int64(len(data)) {
		t.Fatalf("the final name was %v before the publish and the temporary file held %d bytes", !seenAbsent, seenSize)
	}
	if got, _ := os.ReadFile(final); !bytes.Equal(got, data) {
		t.Fatal("the file differs")
	}
	if left := partials(t, r.shared); len(left) != 0 {
		t.Fatalf("temporary files are left: %v", left)
	}
}

func TestAFailedPublishLeavesNeitherAPartialNorATemporaryFile(t *testing.T) {
	r := newRig(t)
	restoreLink := nodefolders.SetLinkFile(func(*os.Root, string, string) error { return errors.New("no links here") })
	defer restoreLink()
	restore := nodefolders.SetRenameNew(func(*os.File, string, string) error { return errors.New("the disk went away") })
	defer restore()
	if _, err := upload(r, readWriteID, "never.bin", []byte("payload"), false); err == nil {
		t.Fatal("a failed publish was reported as done")
	}
	if _, err := os.Lstat(filepath.Join(r.shared, "never.bin")); err == nil {
		t.Fatal("a partial file is visible")
	}
	if left := partials(t, r.shared); len(left) != 0 {
		t.Fatalf("temporary files are left: %v", left)
	}
}

func TestAFileThatAppearsDuringTheCopyIsNotReplaced(t *testing.T) {
	r := newRig(t)
	restoreLink := nodefolders.SetLinkFile(func(*os.Root, string, string) error { return errors.New("no links here") })
	defer restoreLink()
	restore := nodefolders.SetRenameNew(func(*os.File, string, string) error {
		r.write(r.shared, "raced.txt", "the other writer's")
		return fs.ErrExist
	})
	defer restore()
	_, err := upload(r, readWriteID, "raced.txt", []byte("mine"), false)
	if !errors.Is(err, nodefolders.ErrExists) {
		t.Fatalf("an upload onto a file that appeared: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.shared, "raced.txt")); string(got) != "the other writer's" {
		t.Fatalf("the file holds %q", got)
	}
	if left := partials(t, r.shared); len(left) != 0 {
		t.Fatalf("temporary files are left: %v", left)
	}
}

func TestWhereNoAtomicRenameExistsTheCopyStillRefusesToReplace(t *testing.T) {
	r := newRig(t)
	restoreLink := nodefolders.SetLinkFile(func(*os.Root, string, string) error { return errors.New("no links here") })
	defer restoreLink()
	restore := nodefolders.SetRenameNew(func(*os.File, string, string) error { return nodefolders.ErrNoAtomicRename })
	defer restore()
	if _, err := upload(r, readWriteID, "plain.txt", []byte("first"), false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.shared, "plain.txt")); string(got) != "first" {
		t.Fatalf("the file holds %q", got)
	}
	restore()
	restore = nodefolders.SetRenameNew(func(*os.File, string, string) error {
		r.write(r.shared, "kept.txt", "kept")
		return nodefolders.ErrNoAtomicRename
	})
	defer restore()
	if _, err := upload(r, readWriteID, "kept.txt", []byte("other"), false); !errors.Is(err, nodefolders.ErrExists) {
		t.Fatalf("an upload onto a file that appeared: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.shared, "kept.txt")); string(got) != "kept" {
		t.Fatalf("the file holds %q", got)
	}
	if left := partials(t, r.shared); len(left) != 0 {
		t.Fatalf("temporary files are left: %v", left)
	}
}

func TestAnUploadWhoseAreaMarkChangedIsRefused(t *testing.T) {
	r := newRig(t)
	s := newSteps(t, r, "marked.txt", []byte("the declared bytes"))
	if rec := s.start(); rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	mark := filepath.Join(r.shared, nodefolders.ReservedDir, "area")
	if err := os.WriteFile(mark, []byte(strings.Repeat("9", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := s.put(); rec.Code == http.StatusOK || s.code(rec) != "staging_foreign" {
		t.Fatalf("an append under another mark: %d %s", rec.Code, rec.Body)
	}
}

type cutting struct {
	next   http.RoundTripper
	suffix string
	method string
	cuts   *int
}

type brokenBody struct{ head io.Reader }

func (b *brokenBody) Read(p []byte) (int, error) {
	n, err := b.head.Read(p)
	if errors.Is(err, io.EOF) {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func (*brokenBody) Close() error { return nil }

func (c cutting) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := c.next.RoundTrip(req)
	if err != nil || *c.cuts > 0 || req.Method != c.method || !strings.HasSuffix(req.URL.Path, c.suffix) {
		return res, err
	}
	*c.cuts++
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	res.Body = &brokenBody{head: bytes.NewReader(data[:len(data)/2])}
	res.ContentLength = -1
	return res, nil
}

func TestAReplyCutAfterItsHeadersIsRetriedAndTheUploadStillSucceeds(t *testing.T) {
	for _, cut := range []struct{ method, suffix string }{
		{http.MethodPost, "/uploads"},
		{http.MethodPut, ""},
		{http.MethodPost, "/finish"},
		{http.MethodPost, "/commit"},
	} {
		r := newRig(t)
		var cuts int
		client := nodefolders.NewClient(&http.Client{Transport: cutting{next: direct{h: r.h, identity: identity}, method: cut.method, suffix: cut.suffix, cuts: &cuts}}, user)
		data := []byte("a reply that is cut in the middle")
		got, err := client.Upload(context.Background(), readWriteID, "cut.txt", false, bytes.NewReader(data), int64(len(data)))
		if err != nil || got.Size != int64(len(data)) {
			t.Fatalf("%s %q: %v, %v", cut.method, cut.suffix, got, err)
		}
		if cuts != 1 {
			t.Fatalf("%s %q: the reply was cut %d times", cut.method, cut.suffix, cuts)
		}
		if written, _ := os.ReadFile(filepath.Join(r.shared, "cut.txt")); !bytes.Equal(written, data) {
			t.Fatalf("%s %q: the file holds %q", cut.method, cut.suffix, written)
		}
	}
}

type delaying struct {
	next    http.RoundTripper
	delayed **http.Request
	seen    *[]string
}

func (d delaying) RoundTrip(req *http.Request) (*http.Response, error) {
	*d.seen = append(*d.seen, req.Method+" "+req.URL.Path[strings.LastIndex(req.URL.Path, "/"):])
	if !strings.HasSuffix(req.URL.Path, "/commit") {
		return d.next.RoundTrip(req)
	}
	*d.delayed = req.Clone(context.Background())
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestACommitThatGetsNoAnswerIsCalledOffSoItsDelayedArrivalPublishesNothing(t *testing.T) {
	r := newRig(t)
	var delayed *http.Request
	var seen []string
	client := nodefolders.NewClient(&http.Client{Transport: delaying{next: direct{h: r.h, identity: identity}, delayed: &delayed, seen: &seen}}, user)
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if _, err := client.Upload(ctx, readWriteID, "late.txt", false, bytes.NewReader([]byte("held")), 4); err == nil {
		t.Fatal("a commit nobody answered was reported as done")
	}
	if delayed == nil || !slices.Contains(seen, "POST /abort") {
		t.Fatalf("the client sent %v and no abort for the commit that got no answer", seen)
	}
	rec := httptest.NewRecorder()
	delayed.Header.Set(nodefolders.IdentityHeader, identity)
	r.h.ServeHTTP(rec, delayed)
	if rec.Code == http.StatusOK {
		t.Fatalf("the delayed commit: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "late.txt")); err == nil {
		t.Fatal("a commit that arrived after its abort published")
	}
}
