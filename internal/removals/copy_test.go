package removals

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const otherInstallation = "fedcba9876543210fedcba9876543210"

func logBytes(t *testing.T, installation string, since int64, recs ...Record) []byte {
	t.Helper()
	raw, err := encodeLines(header{Format: logFormat, Installation: installation, Since: since}, recs)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

var disabledAt = time.Now()

func disabled(seqs ...int64) []Record {
	var out []Record
	for _, seq := range seqs {
		out = append(out, rec(seq, AccountDisabled, 0, seq+100, 0, 0, disabledAt))
	}
	return out
}

func writeLog(t *testing.T, dir string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, FileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestACopyLeavesOutALineThatIsHalfWritten(t *testing.T) {
	dir := t.TempDir()
	whole := logBytes(t, testInstallation, 0, disabled(1, 2)...)
	writeLog(t, dir, append(bytes.Clone(whole), []byte(`{"seq":3,"kind":"account_dis`)...))
	raw, c, err := Copy(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, whole) || c.Last() != 2 {
		t.Fatalf("copied %q, want the two whole lines", raw)
	}
	if _, err := Place(filepath.Join(t.TempDir(), "log"), raw, Source{Made: time.Now()}, false); err != nil {
		t.Fatalf("the copy can't be put in place: %v", err)
	}
}

func whileWaiting(t *testing.T, f func()) {
	t.Helper()
	was := copyWait
	copyWait = func(ctx context.Context) error {
		f()
		return ctx.Err()
	}
	t.Cleanup(func() { copyWait = was })
}

func TestACopyTakesBackWhatTheServerTookBackWhileItWasRead(t *testing.T) {
	dir := t.TempDir()
	refused := rec(2, AccountDisabled, 0, 7, 0, 0, time.Now())
	writeLog(t, dir, logBytes(t, testInstallation, 0, append(disabled(1), refused)...))
	mended := logBytes(t, testInstallation, 0, disabled(1, 2)...)
	whileWaiting(t, func() { writeLog(t, dir, mended) })
	raw, _, err := Copy(context.Background(), dir)
	if err != nil || !bytes.Equal(raw, mended) {
		t.Fatalf("copied %q, %v; want the log without the write that was taken back", raw, err)
	}
}

func TestACopyIsOnlyWhatALaterReadStillHolds(t *testing.T) {
	whileWaiting(t, func() {})
	first := logBytes(t, testInstallation, 0, disabled(1)...)
	failed := append(bytes.Clone(first), []byte("the first half of a write that failed and the end of the next one\n")...)
	mended := logBytes(t, testInstallation, 0, disabled(1, 2)...)
	grown := logBytes(t, testInstallation, 0, disabled(1, 2, 3)...)
	reads := [][]byte{failed, mended, grown}
	got, err := settled(context.Background(), func() ([]byte, error) {
		next := reads[0]
		reads = reads[1:]
		return next, nil
	})
	if err != nil || !bytes.Equal(got, mended) {
		t.Fatalf("copied %q, %v; want the read that the next one extends", got, err)
	}
	flip := []byte("one")
	other := []byte("two")
	if _, err := settled(context.Background(), func() ([]byte, error) { flip, other = other, flip; return flip, nil }); err == nil {
		t.Fatal("a log that never stayed the same was copied")
	}
}

type flakyFile struct {
	logFile
	n int
}

func (f *flakyFile) Write(p []byte) (int, error) {
	f.n++
	if f.n%3 == 0 {
		n, _ := f.logFile.Write(p[:len(p)-7])
		return n, errors.New("disk full")
	}
	return f.logFile.Write(p)
}

func TestACopyIsValidAndCurrentWhateverTheServerDoesToTheLog(t *testing.T) {
	whileWaiting(t, func() { time.Sleep(time.Millisecond) })
	dir := t.TempDir()
	l, _ := openLog(t, dir, 0)
	if err := l.Append(disabled(1)); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		old := time.Now().Add(-2 * Keep)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			l.mu.Lock()
			if _, wrapped := l.f.(*flakyFile); !wrapped {
				l.f = &flakyFile{logFile: l.f}
			}
			l.mu.Unlock()
			at := time.Now()
			if i%20 == 0 {
				at = old
			}
			_, _ = l.AppendNumbered([]Record{rec(1, AccountDisabled, 0, int64(i)+1, 0, 0, at)})
			if i%25 == 24 {
				_, _ = l.Compact(time.Now())
			}
			time.Sleep(200 * time.Microsecond)
		}
	}()
	last := func() int64 {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.contents.Last()
	}
	for range 60 {
		before := last()
		raw, c, err := Copy(context.Background(), dir)
		if err != nil {
			t.Errorf("a copy of the live log: %v", err)
			break
		}
		if c.Last() < before {
			t.Errorf("the copy ends at %d, but the log already held %d when it began", c.Last(), before)
		}
		if _, end, err := parse(raw); err != nil || end != len(raw) {
			t.Errorf("the copy isn't whole lines: %v", err)
		}
	}
	close(stop)
	<-done
}

func TestACopyThatCannotBeMadeSaysWhy(t *testing.T) {
	for name, tc := range map[string]struct {
		dir  func(t *testing.T) string
		want Problem
	}{
		"not configured": {func(*testing.T) string { return "" }, ProblemNotConfigured},
		"no directory":   {func(t *testing.T) string { return filepath.Join(t.TempDir(), "none") }, ProblemMissing},
		"no file":        {func(t *testing.T) string { return t.TempDir() }, ProblemMissing},
		"damaged": {func(t *testing.T) string {
			dir := t.TempDir()
			writeLog(t, dir, []byte("not a log\n"))
			return dir
		}, ProblemInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := Copy(context.Background(), tc.dir(t))
			wantProblem(t, err, tc.want)
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	writeLog(t, dir, logBytes(t, testInstallation, 0))
	if _, _, err := Copy(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled copy = %v", err)
	}
}

func readRaw(t *testing.T, p string) []byte {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestPlacingALogOnANewMachineSaysWhenItWasCopied(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "log")
	copied := time.Date(2026, 12, 1, 2, 3, 4, 5, time.UTC)
	raw := logBytes(t, testInstallation, 0, disabled(1, 2)...)
	res, err := Place(dir, raw, Source{Made: copied}, false)
	if err != nil || res.Kept || res.Records != 2 || res.Aside != "" {
		t.Fatalf("placed %+v, %v", res, err)
	}
	c, err := Read(dir)
	if err != nil || c.Last() != 2 {
		t.Fatalf("read %+v, %v", c, err)
	}
	later := copied.Add(time.Hour)
	for made, want := range map[time.Time]time.Time{copied.Add(-time.Hour): copied, copied: copied, later: later} {
		if at, ok := KnownUntil(dir, c, made, ""); !ok || !at.Equal(want) {
			t.Errorf("a backup of %v: known until %v, %v; want %v", made, at, ok, want)
		}
	}
	other := c
	other.Installation = otherInstallation
	if _, ok := KnownUntil(dir, other, copied, ""); ok {
		t.Fatal("the mark of one installation's copy counts for another's log")
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the log = %v, %v; want owner-only", info, err)
	}
	l, _ := openLog(t, dir, 2)
	if err := l.Append(disabled(3)); err != nil {
		t.Fatalf("the server can't go on writing a log put in place: %v", err)
	}
}

func TestALogAServerTookOverIsLiveForTheBackupsMadeSince(t *testing.T) {
	dir := t.TempDir()
	copied := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := Place(dir, logBytes(t, testInstallation, 0, disabled(1)...), Source{Made: copied}, false); err != nil {
		t.Fatal(err)
	}
	l, c := openLog(t, dir, 1)
	if got := Adoption(dir, testInstallation); got != "" {
		t.Fatalf("a copy no server started on is marked as taken over: %q", got)
	}
	if err := l.adopt(); err != nil {
		t.Fatal(err)
	}
	own := Adoption(dir, testInstallation)
	if err := l.adopt(); err != nil || own == "" || Adoption(dir, testInstallation) != own {
		t.Fatalf("the mark %q changed at the next start to %q (%v)", own, Adoption(dir, testInstallation), err)
	}
	if got := Adoption(dir, otherInstallation); got != "" {
		t.Fatalf("another installation is given the mark %q", got)
	}
	for _, made := range []time.Time{copied.Add(-time.Hour), copied.Add(time.Hour)} {
		if at, ok := KnownUntil(dir, c, made, own); ok {
			t.Fatalf("a backup of the new server counts as one with unknown removals, from %v", at)
		}
		want := made
		if copied.After(made) {
			want = copied
		}
		for _, foreign := range []string{"", "ANOTHERSERVERSMARK"} {
			if at, ok := KnownUntil(dir, c, made, foreign); !ok || !at.Equal(want) {
				t.Fatalf("a backup of another server (%q) of %v: known until %v, %v; want %v", foreign, made, at, ok, want)
			}
		}
	}
	if _, err := Place(dir, logBytes(t, testInstallation, 0, disabled(1, 2)...), Source{Made: copied}, false); err != nil {
		t.Fatal(err)
	}
	if got := Adoption(dir, testInstallation); got != "" {
		t.Fatalf("a newer copy put in place keeps the mark %q", got)
	}
}

func TestACopyThatWasIncompleteIsKnownOnlyToItsLastRecord(t *testing.T) {
	made := time.Now().UTC()
	last := made.Add(-72 * time.Hour).Truncate(time.Second)
	for name, tc := range map[string]struct {
		records []Record
		want    time.Time
	}{
		"with a record": {records: []Record{rec(1, AccountDisabled, 0, 5, 0, 0, last)}, want: last},
		"with none":     {},
	} {
		dir := t.TempDir()
		res, err := Place(dir, logBytes(t, testInstallation, 0, tc.records...), Source{Made: made, Incomplete: true}, false)
		if err != nil || !res.Known.Equal(tc.want) {
			t.Fatalf("%s: placed %+v, %v; want known %v", name, res, err, tc.want)
		}
		c, err := Read(dir)
		if err != nil {
			t.Fatal(err)
		}
		older := last.Add(-time.Hour)
		want := older
		if tc.want.After(older) {
			want = tc.want
		}
		if at, ok := KnownUntil(dir, c, older, ""); !ok || !at.Equal(want) {
			t.Errorf("%s: older data known until %v, %v; want %v", name, at, ok, want)
		}
	}
}

func TestTwoLogsThatEachMayHoldMoreAreNeitherKeptNorReplaced(t *testing.T) {
	at := time.Now()
	old := at.Add(-Keep - time.Hour)
	one := func(seq, user int64, at time.Time) Record { return rec(seq, AccountDisabled, 0, user, 0, 0, at) }
	for name, tc := range map[string]struct {
		there, backup []byte
		kept, refused bool
	}{
		"the numbers were used again": {
			there: logBytes(t, testInstallation, 0, one(1, 9, at), one(2, 10, at)), backup: logBytes(t, testInstallation, 0, one(1, 5, at)), refused: true},
		"the numbers were used again, fewer": {
			there: logBytes(t, testInstallation, 0, one(1, 9, at)), backup: logBytes(t, testInstallation, 0, one(1, 5, at), one(2, 6, at)), refused: true},
		"the one there began after records of the backup's": {
			there: logBytes(t, testInstallation, 5, one(6, 9, at)), backup: logBytes(t, testInstallation, 0, one(1, 5, at)), refused: true},
		"the one there is empty and began after all of the backup's": {
			there: logBytes(t, testInstallation, 5), backup: logBytes(t, testInstallation, 0, one(1, 5, at)), refused: true},
		"an old record whose number was used again": {
			there: logBytes(t, testInstallation, 0, one(1, 9, at), one(2, 10, at)), backup: logBytes(t, testInstallation, 0, one(1, 5, old)), refused: true},
		"the backup's dropped records the one there never had": {
			there: logBytes(t, testInstallation, 3, one(4, 9, at), one(9, 9, at)), backup: logBytes(t, testInstallation, 8), refused: true},
		"the one there dropped only what a log no longer keeps": {
			there: logBytes(t, testInstallation, 1, one(2, 6, at), one(3, 7, at)), backup: logBytes(t, testInstallation, 0, one(1, 5, old), one(2, 6, at)), kept: true},
		"the backup's holds all of the one there": {
			there: logBytes(t, testInstallation, 1), backup: logBytes(t, testInstallation, 0, one(1, 5, at), one(2, 6, at))},
	} {
		for _, setAside := range []bool{false, true} {
			dir := t.TempDir()
			writeLog(t, dir, tc.there)
			res, err := Place(dir, tc.backup, Source{Made: at}, setAside)
			if tc.refused {
				wantProblem(t, err, ProblemDiverged)
				if names := listed(t, dir); len(names) != 1 || !bytes.Equal(readRaw(t, filepath.Join(dir, FileName)), tc.there) {
					t.Errorf("%s: the refusal changed the directory: %v", name, names)
				}
				continue
			}
			if err != nil || res.Kept != tc.kept {
				t.Errorf("%s: placed %+v, %v; want kept %v", name, res, err, tc.kept)
			}
		}
	}
}

func listed(t *testing.T, dir string) []string {
	t.Helper()
	found, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range found {
		names = append(names, e.Name())
	}
	return names
}

func TestPlacingALogNeverReplacesANewerOne(t *testing.T) {
	dir := t.TempDir()
	live := logBytes(t, testInstallation, 0, disabled(1, 2, 3)...)
	writeLog(t, dir, live)
	for _, setAside := range []bool{false, true} {
		for _, last := range [][]int64{{1, 2}, {1, 2, 3}} {
			res, err := Place(dir, logBytes(t, testInstallation, 0, disabled(last...)...), Source{Made: time.Now()}, setAside)
			if err != nil || !res.Kept {
				t.Fatalf("placed %+v, %v; want the live log kept", res, err)
			}
		}
	}
	if !bytes.Equal(readRaw(t, filepath.Join(dir, FileName)), live) {
		t.Fatal("the live log changed")
	}
	if _, err := os.Stat(filepath.Join(dir, MarkerName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a live log that was kept is marked as a copy: %v", err)
	}
}

func TestPlacingANewerCopyKeepsTheOlderOneAside(t *testing.T) {
	dir := t.TempDir()
	older := logBytes(t, testInstallation, 0, disabled(1)...)
	writeLog(t, dir, older)
	res, err := Place(dir, logBytes(t, testInstallation, 0, disabled(1, 2)...), Source{Made: time.Now()}, false)
	if err != nil || res.Kept || res.Aside == "" {
		t.Fatalf("placed %+v, %v", res, err)
	}
	if !bytes.Equal(readRaw(t, filepath.Join(dir, res.Aside)), older) {
		t.Fatal("the older copy isn't kept aside as it was")
	}
	if c, err := Read(dir); err != nil || c.Last() != 2 {
		t.Fatalf("read %+v, %v", c, err)
	}
}

func TestPlacingALogOverAnotherInstallationsOrADamagedOneNeedsItSetAside(t *testing.T) {
	for name, tc := range map[string]struct {
		there []byte
		want  Problem
	}{
		"another installation's": {logBytes(t, otherInstallation, 0, disabled(1, 2, 3)...), ProblemOtherInstallation},
		"a damaged one":          {[]byte("not a log\n"), ProblemInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeLog(t, dir, tc.there)
			raw := logBytes(t, testInstallation, 0, disabled(1)...)
			_, err := Place(dir, raw, Source{Made: time.Now()}, false)
			wantProblem(t, err, tc.want)
			if !bytes.Equal(readRaw(t, filepath.Join(dir, FileName)), tc.there) {
				t.Fatal("a refused log changed the one that was there")
			}
			res, err := Place(dir, raw, Source{Made: time.Now()}, true)
			if err != nil || !strings.HasPrefix(res.Aside, asidePrefix) {
				t.Fatalf("placed %+v, %v", res, err)
			}
			if !bytes.Equal(readRaw(t, filepath.Join(dir, res.Aside)), tc.there) {
				t.Fatal("the log that was there isn't kept aside as it was")
			}
			if !bytes.Equal(readRaw(t, filepath.Join(dir, FileName)), raw) {
				t.Fatal("the backup's log isn't in place")
			}
		})
	}
}

func TestALogThatIsNotWholeIsNotPutInPlace(t *testing.T) {
	whole := logBytes(t, testInstallation, 0, disabled(1, 2)...)
	for name, raw := range map[string][]byte{
		"nothing":     nil,
		"not a log":   []byte("x\n"),
		"cut short":   whole[:len(whole)-5],
		"extra bytes": append(bytes.Clone(whole), 'x'),
	} {
		dir := filepath.Join(t.TempDir(), "log")
		_, err := Place(dir, raw, Source{Made: time.Now()}, true)
		if p, _ := ProblemOf(err); p != ProblemInvalid {
			t.Errorf("%s: %v, want %s", name, err, ProblemInvalid)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the refused log made its directory", name)
		}
	}
}
