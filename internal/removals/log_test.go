package removals

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testInstallation = "0123456789abcdef0123456789abcdef"

func rec(seq int64, kind Kind, ws, user, target, gen int64, at time.Time) Record {
	return Record{Seq: seq, Kind: kind, Workspace: ws, User: user, Target: target, Generation: gen, At: at.UTC().Format(stampFormat)}
}

func openLog(t *testing.T, dir string, counter int64) (*Log, Contents) {
	t.Helper()
	l, c, err := Open(dir, testInstallation, counter)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, c
}

func wantProblem(t *testing.T, err error, want Problem) {
	t.Helper()
	if p, ok := ProblemOf(err); !ok || p != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
}

func TestALogIsWrittenDurablyAndReadBack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "log")
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	l, c := openLog(t, dir, 4)
	if c.Since != 4 || c.Installation != testInstallation || len(c.Records) != 0 {
		t.Fatalf("a new log = %+v", c)
	}
	recs := []Record{rec(5, MemberRemoved, 1, 2, 0, 9, now), rec(6, SpaceMemberRemoved, 1, 2, 3, 7, now), rec(7, AccountDisabled, 0, 2, 0, 0, now)}
	if err := l.Append(recs); err != nil {
		t.Fatal(err)
	}
	got, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Since != 4 || len(got.Records) != 3 || got.Records[1] != recs[1] || got.Last() != 7 {
		t.Fatalf("read back %+v", got)
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the log file = %v, %v; want owner-only", info, err)
	}
	if dirInfo, err := os.Stat(dir); err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("the log directory = %v, %v; want owner-only", dirInfo, err)
	}
}

func TestAnAppendOfARecordOfTheWrongShapeWritesNothing(t *testing.T) {
	dir := t.TempDir()
	l, _ := openLog(t, dir, 0)
	now := time.Now()
	for _, bad := range []Record{
		rec(1, "member_left", 1, 2, 0, 3, now),
		rec(1, MemberRemoved, 0, 2, 0, 3, now),
		rec(1, MemberRemoved, 1, 2, 0, 0, now),
		rec(1, AccountDisabled, 1, 2, 0, 0, now),
		rec(1, SpaceMemberRemoved, 1, 2, 0, 3, now),
		{Seq: 1, Kind: AccountDisabled, User: 2, At: "yesterday"},
	} {
		if err := l.Append([]Record{bad}); err == nil {
			t.Fatalf("appended %+v", bad)
		}
	}
	if c, err := Read(dir); err != nil || len(c.Records) != 0 {
		t.Fatalf("read %+v, %v", c, err)
	}
}

func TestReadIsStrictAndSaysWhichProblem(t *testing.T) {
	dir := t.TempDir()
	if _, err := Read(""); err == nil {
		t.Fatal("no directory read")
	} else {
		wantProblem(t, err, ProblemMissing)
	}
	_, err := Read(dir)
	wantProblem(t, err, ProblemMissing)
	head := `{"format":1,"installation":"` + testInstallation + `","since":0}` + "\n"
	good := `{"seq":1,"kind":"account_disabled","workspace":0,"user":2,"target":0,"generation":0,"at":"2026-12-01T00:00:00.000Z"}` + "\n"
	for name, content := range map[string]string{
		"an unknown field":       head + `{"seq":1,"kind":"account_disabled","workspace":0,"user":2,"target":0,"generation":0,"at":"2026-12-01T00:00:00.000Z","email":"a@example.com"}` + "\n",
		"an unknown kind":        head + strings.Replace(good, "account_disabled", "account_renamed", 1),
		"a fraction":             head + strings.Replace(good, `"user":2`, `"user":2.5`, 1),
		"a second value":         head + strings.TrimSuffix(good, "\n") + " {}\n",
		"a record before since":  strings.Replace(head, `"since":0`, `"since":1`, 1) + good,
		"a number repeated":      head + good + strings.Replace(good, `"user":2`, `"user":3`, 1),
		"a number going back":    head + strings.Replace(good, `"seq":1`, `"seq":2`, 1) + good,
		"another format":         strings.Replace(head, `"format":1`, `"format":2`, 1) + good,
		"no installation":        strings.Replace(head, testInstallation, "", 1) + good,
		"no header":              good,
		"a bad time":             head + strings.Replace(good, "2026-12-01T00:00:00.000Z", "2026-12-01", 1),
		"a header with no lines": strings.TrimSuffix(head, "\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Read(dir)
		if p, _ := ProblemOf(err); p != ProblemInvalid {
			t.Errorf("%s: err = %v, want %s", name, err, ProblemInvalid)
		}
	}
	if err := os.Remove(filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, FileName), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = Read(dir)
	wantProblem(t, err, ProblemInvalid)
}

func TestATornLastLineIsIgnoredAndCutOffWhenTheServerOpensTheLog(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	l, _ := openLog(t, dir, 0)
	if err := l.Append([]Record{rec(1, AccountDisabled, 0, 2, 0, 0, now)}); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, FileName), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":2,"kind":"acc`); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	c, err := Read(dir)
	if err != nil || len(c.Records) != 1 {
		t.Fatalf("read %+v, %v", c, err)
	}
	l, _ = openLog(t, dir, 1)
	if err := l.Append([]Record{rec(2, AccountPurged, 0, 3, 0, 0, now)}); err != nil {
		t.Fatal(err)
	}
	c, err = Read(dir)
	if err != nil || len(c.Records) != 2 || c.Records[1].Kind != AccountPurged {
		t.Fatalf("after reopening: %+v, %v", c, err)
	}
}

func TestOpenRefusesALogOfAnotherInstallationOrOneThatStartsAfterTheDatabase(t *testing.T) {
	dir := t.TempDir()
	l, _ := openLog(t, dir, 10)
	_ = l.Close()
	if _, _, err := Open(dir, strings.Repeat("f", 32), 10); err == nil {
		t.Fatal("another installation's log opened")
	} else {
		wantProblem(t, err, ProblemOtherInstallation)
	}
	if _, _, err := Open(dir, testInstallation, 9); err == nil {
		t.Fatal("a log that starts after the database opened")
	} else {
		wantProblem(t, err, ProblemTooShort)
	}
}

func TestALogTheServerCannotWriteRefusesToOpenWithItsOwnProblem(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory")
	}
	empty := filepath.Join(t.TempDir(), "volume")
	if err := os.Mkdir(empty, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(empty, 0o700) })
	held := t.TempDir()
	l, _ := openLog(t, held, 0)
	_ = l.Close()
	if err := os.Chmod(filepath.Join(held, FileName), 0o200); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"an empty directory of another owner": empty, "a log it can't read": held} {
		if _, _, err := Open(dir, testInstallation, 0); err == nil {
			t.Fatalf("%s: opened", name)
		} else {
			wantProblem(t, err, ProblemUnwritable)
		}
	}
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Fatalf("something was written: %v", entries)
	}
}

func TestADatabaseAheadOfTheLogStartsTheLogAgainFromIt(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	l, _ := openLog(t, dir, 0)
	if err := l.Append([]Record{rec(1, AccountDisabled, 0, 2, 0, 0, now)}); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	_, c := openLog(t, dir, 5)
	if c.Since != 5 || len(c.Records) != 0 {
		t.Fatalf("after removals that were never logged, the log = %+v, want it to start at 5", c)
	}
}

func TestCompactDropsRecordsOlderThanTheLogKeepsAndRemembersWhereItStarts(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	l, _ := openLog(t, dir, 0)
	old := now.Add(-Keep - time.Hour)
	if err := l.Append([]Record{
		rec(1, AccountDisabled, 0, 2, 0, 0, old), rec(2, AccountDisabled, 0, 3, 0, 0, old),
		rec(3, AccountDisabled, 0, 4, 0, 0, now.Add(-Keep+time.Hour)), rec(4, AccountDisabled, 0, 5, 0, 0, now),
	}); err != nil {
		t.Fatal(err)
	}
	n, err := l.Compact(now)
	if err != nil || n != 2 {
		t.Fatalf("compact = %d, %v; want 2 dropped", n, err)
	}
	c, err := Read(dir)
	if err != nil || c.Since != 2 || len(c.Records) != 2 || c.Records[0].Seq != 3 {
		t.Fatalf("after compaction: %+v, %v", c, err)
	}
	if n, err := l.Compact(now); err != nil || n != 0 {
		t.Fatalf("a second compaction = %d, %v", n, err)
	}
	if err := l.Append([]Record{rec(5, AccountDisabled, 0, 6, 0, 0, now)}); err != nil {
		t.Fatal(err)
	}
	if c, err := Read(dir); err != nil || len(c.Records) != 3 {
		t.Fatalf("an append after compaction: %+v, %v", c, err)
	}
	if _, err := os.Stat(filepath.Join(dir, tempName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the compaction's temporary file is left: %v", err)
	}
}

type faultyFile struct {
	logFile
	writeHalf  bool
	failTrunc  bool
	failedOnce bool
}

func (f *faultyFile) Write(p []byte) (int, error) {
	if f.writeHalf && !f.failedOnce {
		f.failedOnce = true
		n, _ := f.logFile.Write(p[:len(p)/2])
		return n, errors.New("disk full")
	}
	return f.logFile.Write(p)
}

func (f *faultyFile) Truncate(size int64) error {
	if f.failTrunc {
		return errors.New("input/output error")
	}
	return f.logFile.Truncate(size)
}

func TestAWriteThatFailsPartWayIsTakenBackAndTheNextAppendStillReads(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	l, _ := openLog(t, dir, 0)
	if err := l.Append([]Record{rec(1, AccountDisabled, 0, 2, 0, 0, now)}); err != nil {
		t.Fatal(err)
	}
	l.f = &faultyFile{logFile: l.f, writeHalf: true}
	if err := l.Append([]Record{rec(2, AccountDisabled, 0, 3, 0, 0, now), rec(3, AccountDisabled, 0, 4, 0, 0, now)}); err == nil {
		t.Fatal("a write that failed part-way was accepted")
	}
	if err := l.Append([]Record{rec(2, AccountPurged, 0, 5, 0, 0, now)}); err != nil {
		t.Fatalf("the append after a failed one: %v", err)
	}
	c, err := Read(dir)
	if err != nil {
		t.Fatalf("the log no longer reads: %v", err)
	}
	if len(c.Records) != 2 || c.Records[1].Kind != AccountPurged || c.Records[1].User != 5 {
		t.Fatalf("read back %+v", c.Records)
	}
}

func TestALogThatCannotTakeBackAFailedWriteRefusesEveryLaterAppend(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	l, _ := openLog(t, dir, 0)
	good := l.f
	l.f = &faultyFile{logFile: good, writeHalf: true, failTrunc: true}
	if err := l.Append([]Record{rec(1, AccountDisabled, 0, 2, 0, 0, now)}); err == nil {
		t.Fatal("accepted")
	} else {
		wantProblem(t, err, ProblemUnwritable)
	}
	l.f = good
	if err := l.Append([]Record{rec(2, AccountDisabled, 0, 3, 0, 0, now)}); err == nil {
		t.Fatal("a log with a torn line in it took another record")
	} else {
		wantProblem(t, err, ProblemUnwritable)
	}
}

func TestRecordsAreNumberedAfterTheLogsLastSoNumbersNeverRepeat(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	l, _ := openLog(t, dir, 0)
	if err := l.Append([]Record{rec(3, AccountDisabled, 0, 2, 0, 0, now)}); err != nil {
		t.Fatal(err)
	}
	if err := l.Append([]Record{rec(3, AccountDisabled, 0, 9, 0, 0, now)}); err == nil {
		t.Fatal("a record with a number already in the log was appended")
	}
	got, err := l.AppendNumbered([]Record{rec(3, AccountDisabled, 0, 4, 0, 0, now), rec(4, MemberRemoved, 1, 5, 0, 2, now)})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Seq != 4 || got[1].Seq != 5 {
		t.Fatalf("numbered %+v", got)
	}
	got, err = l.AppendNumbered([]Record{rec(9, AccountDisabled, 0, 6, 0, 0, now)})
	if err != nil || got[0].Seq != 9 {
		t.Fatalf("a record above the log's last keeps its number: %+v, %v", got, err)
	}
	c, err := Read(dir)
	if err != nil || c.Last() != 9 || len(c.Records) != 4 {
		t.Fatalf("read back %+v, %v", c, err)
	}
}

func TestTheLogNeverGrowsPastWhatItsReaderAccepts(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	l, _ := openLog(t, dir, 0)
	l.limit = 2048
	for i := int64(1); i <= 60; i++ {
		if err := l.Append([]Record{rec(i, AccountDisabled, 0, i, 0, 0, now)}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil || info.Size() > l.limit {
		t.Fatalf("the log is %v bytes, over its limit of %d: %v", info.Size(), l.limit, err)
	}
	c, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Last() != 60 || c.Since == 0 || c.Records[0].Seq != c.Since+1 {
		t.Fatalf("after dropping the oldest records: since %d, %d records from %d to %d", c.Since, len(c.Records), c.Records[0].Seq, c.Last())
	}
}
