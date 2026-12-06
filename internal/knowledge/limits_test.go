package knowledge

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestLimitsSetWhileRunningDecideTheNextWriteAndRemoveNothing(t *testing.T) {
	s, _ := newStore(t, Options{LargeFileSize: 100, MaxFileSize: 1000})
	sp := writable(1)
	must[Result](t)(s.PutFile(ctx, sp, "a.bin", bytes.NewReader(bytesOf(500, 'a')), "", alice, ""))

	s.SetLimits(Options{LargeFileSize: 100, MaxFileSize: 400})
	_, err := s.PutFile(ctx, sp, "b.bin", bytes.NewReader(bytesOf(500, 'b')), "", alice, "")
	wantErr(t, err, ErrTooLarge)
	if got := must[Doc](t)(s.Read(ctx, sp, "a.bin", "")); got.Size != 500 {
		t.Fatalf("a file over the new limit changed: %+v", got)
	}

	s.SetLimits(Options{LargeFileSize: 100, MaxFileSize: 1000})
	must[Result](t)(s.PutFile(ctx, sp, "b.bin", bytes.NewReader(bytesOf(500, 'b')), "", alice, ""))
}

func TestARepoCapSetWhileRunningRefusesOnlyWhatIsAdded(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "a.md", bytesOf(2000, 'a'), "", alice, ""))
	s.SetLimits(Options{MaxRepoSize: 10})
	_, err := s.Put(ctx, sp, "b.md", []byte("# B\n"), "", alice, "")
	wantErr(t, err, ErrRepoFull)
	if got := readText(t, s, sp, "a.md", ""); len(got) != 2000 {
		t.Fatalf("a document in a repository over the new cap changed: %d bytes", len(got))
	}
}

func TestALimitAboveTheCeilingIsClampedSoUploadsStillWork(t *testing.T) {
	s, _ := newStore(t, Options{})
	s.SetLimits(Options{MaxFileSize: math.MaxInt64, LargeFileSize: math.MaxInt64, MaxRepoSize: math.MaxInt64, MaxUnversionedSize: math.MaxInt64})
	if got := s.MaxFileSize(); got != MaxLimit || got+1 < 0 {
		t.Fatalf("max file size = %d", got)
	}
	got := s.limits()
	if got.LargeFileSize > got.MaxFileSize || got.MaxRepoSize != MaxLimit || got.MaxUnversionedSize != MaxLimit {
		t.Fatalf("limits = %+v", got)
	}
	must[Result](t)(s.PutFile(ctx, writable(1), "a.bin", bytes.NewReader(bytesOf(10, 'a')), "", alice, ""))
}

type raisesOnRead struct {
	r     io.Reader
	raise func()
	once  sync.Once
}

func (r *raisesOnRead) Read(p []byte) (int, error) {
	r.once.Do(r.raise)
	return r.r.Read(p)
}

func TestADocumentIsStoredWholeOrRefusedWhenTheLimitRisesWhileItIsRead(t *testing.T) {
	s, _ := newStore(t, Options{LargeFileSize: 100, MaxFileSize: 10000})
	sp := writable(1)
	src := &raisesOnRead{
		r:     strings.NewReader("# Long\n" + strings.Repeat("x", 300)),
		raise: func() { s.SetLimits(Options{LargeFileSize: 1000, MaxFileSize: 10000}) },
	}
	_, err := s.PutFile(ctx, sp, "long.md", src, "", alice, "")
	wantErr(t, err, ErrTooLarge)
	if _, err := s.Read(ctx, sp, "long.md", ""); err == nil {
		t.Fatal("the first part of a longer document was stored as the whole")
	}
	whole := "# Long\n" + strings.Repeat("x", 300)
	must[Result](t)(s.PutFile(ctx, sp, "long.md", strings.NewReader(whole), "", alice, ""))
	if got := readText(t, s, sp, "long.md", ""); got != whole {
		t.Fatalf("stored %d bytes of %d", len(got), len(whole))
	}
}

func TestLimitsChangeSafelyBesideWrites(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 20 {
				s.SetLimits(Options{MaxFileSize: int64(1<<20) * int64(i+1)})
			}
		}()
		go func() {
			defer wg.Done()
			for j := range 5 {
				_, _ = s.Put(ctx, sp, fmt.Sprintf("d%d-%d.md", i, j), []byte("# D\n"), "", alice, "")
			}
		}()
	}
	wg.Wait()
}

func TestARawUploadRefusedAtItsCapNamesThatCapWhenTheLimitIsRaisedWhileItIsRead(t *testing.T) {
	w := newWorld(t, Options{MaxFileSize: 100})
	raise := &raisesOnRead{
		r:     strings.NewReader(strings.Repeat("x", 200)),
		raise: func() { w.e.store.SetLimits(Options{MaxFileSize: 1000}) },
	}
	r := httptest.NewRequest(http.MethodPut, spacePath(w.team, "/docs/board.whiteboard.json"), raise)
	r.Header.Set("Content-Type", "application/octet-stream")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(w.alice.cookie)
	rec := httptest.NewRecorder()
	w.e.h.ServeHTTP(rec, r)
	expectCode(t, rec, http.StatusRequestEntityTooLarge, "file_too_large", map[string]any{"path": "board.whiteboard.json", "max": float64(100)})
}
