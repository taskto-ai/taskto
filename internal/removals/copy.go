package removals

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	MarkerName   = "removals.copy.json"
	asidePrefix  = "removals.log.aside-"
	asideFormat  = "20060102T150405Z"
	markerFormat = 1
	markerSize   = 4096
	copyTries    = 40
)

const copyPause = 50 * time.Millisecond

var copyWait = func(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(copyPause):
		return nil
	}
}

func Copy(ctx context.Context, dir string) ([]byte, Contents, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, Contents{}, problem(ProblemNotConfigured, errors.New("no removals log directory is configured"))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, Contents{}, problem(ProblemMissing, err)
	}
	defer root.Close()
	raw, err := settled(ctx, func() ([]byte, error) { return readFile(root) })
	switch {
	case ctx.Err() != nil:
		return nil, Contents{}, ctx.Err()
	case errors.Is(err, fs.ErrNotExist):
		return nil, Contents{}, problem(ProblemMissing, err)
	case err != nil:
		return nil, Contents{}, problem(ProblemInvalid, err)
	}
	c, end, err := parse(raw)
	if err != nil {
		return nil, Contents{}, problem(ProblemInvalid, err)
	}
	return raw[:end], c, nil
}

func settled(ctx context.Context, read func() ([]byte, error)) ([]byte, error) {
	before, err := read()
	if err != nil {
		return nil, err
	}
	for range copyTries {
		if err := copyWait(ctx); err != nil {
			return nil, err
		}
		now, err := read()
		if err != nil {
			return nil, err
		}
		if bytes.HasPrefix(now, before) {
			return before, nil
		}
		before = now
	}
	return nil, errors.New("the log kept changing while it was read")
}

func CheckCopy(ctx context.Context, q querier, c Contents) error {
	installation, err := Installation(ctx, q)
	if err != nil {
		return problem(ProblemInvalid, err)
	}
	if installation != c.Installation {
		return problem(ProblemOtherInstallation, errors.New("the removals log belongs to another installation"))
	}
	counter, err := Counter(ctx, q)
	if err != nil {
		return problem(ProblemInvalid, err)
	}
	if c.Since > counter {
		return problem(ProblemTooShort, errors.New("the removals log starts after this database"))
	}
	reached, err := reaches(ctx, q, c, counter)
	if err != nil {
		return problem(ProblemInvalid, err)
	}
	if !reached {
		return problem(ProblemBehind, errors.New("the removals log ends before this database: the server isn't writing it"))
	}
	return nil
}

func reaches(ctx context.Context, q querier, c Contents, counter int64) (bool, error) {
	waiting, found, err := firstWaiting(ctx, q)
	if err != nil {
		return false, err
	}
	if found {
		counter = min(counter, waiting-1)
	}
	return c.Last() >= counter, nil
}

type marker struct {
	Format       int       `json:"format"`
	Installation string    `json:"installation"`
	Copied       time.Time `json:"copied"`
	Adoption     string    `json:"adoption,omitempty"`
}

func readMarker(root *os.Root, installation string) (marker, bool) {
	info, err := root.Lstat(MarkerName)
	if err != nil || !info.Mode().IsRegular() || info.Size() > markerSize {
		return marker{}, false
	}
	raw, err := root.ReadFile(MarkerName)
	if err != nil {
		return marker{}, false
	}
	var m marker
	if strict(raw, &m) != nil || m.Format != markerFormat || m.Installation != installation {
		return marker{}, false
	}
	return m, true
}

func markerIn(dir, installation string) (marker, bool) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return marker{}, false
	}
	defer root.Close()
	return readMarker(root, installation)
}

func Adoption(dir, installation string) string {
	m, _ := markerIn(dir, installation)
	return m.Adoption
}

func KnownUntil(dir string, c Contents, made time.Time, adoption string) (time.Time, bool) {
	m, ok := markerIn(dir, c.Installation)
	if !ok || m.Adoption != "" && m.Adoption == adoption {
		return time.Time{}, false
	}
	if made.After(m.Copied) {
		return made, true
	}
	return m.Copied, true
}

func (l *Log) adopt() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	m, ok := readMarker(l.root, l.contents.Installation)
	if !ok || m.Adoption != "" {
		return nil
	}
	m.Adoption = rand.Text()
	return l.mark(m)
}

type Placed struct {
	Records int
	Kept    bool
	Aside   string
	Known   time.Time
}

type Source struct {
	Made       time.Time
	Incomplete bool
}

func (s Source) knownUntil(c Contents) time.Time {
	switch {
	case !s.Incomplete:
		return s.Made.UTC()
	case len(c.Records) == 0:
		return time.Time{}
	}
	return c.Records[len(c.Records)-1].Time().UTC()
}

func Place(dir string, raw []byte, from Source, setAside bool) (Placed, error) {
	c, end, err := parse(raw)
	if err != nil {
		return Placed{}, problem(ProblemInvalid, err)
	}
	if end != len(raw) {
		return Placed{}, problem(ProblemInvalid, errors.New("the log ends in the middle of a line"))
	}
	if !filepath.IsAbs(dir) {
		return Placed{}, problem(ProblemNotConfigured, errors.New("no removals log directory is configured"))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Placed{}, problem(ProblemUnwritable, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Placed{}, problem(ProblemUnwritable, err)
	}
	l := &Log{root: root, limit: maxSize}
	defer func() { _ = l.Close() }()
	if l.dir, err = root.Open("."); err != nil {
		return Placed{}, problem(ProblemUnwritable, err)
	}
	exists, keep, err := l.compare(c, setAside, time.Now())
	if err != nil {
		return Placed{}, err
	}
	if keep {
		return Placed{Kept: true, Known: from.knownUntil(c)}, nil
	}
	res := Placed{Records: len(c.Records), Known: from.knownUntil(c)}
	if exists {
		res.Aside = asidePrefix + time.Now().UTC().Format(asideFormat)
		if err := root.Link(FileName, res.Aside); err != nil {
			return Placed{}, problem(ProblemUnwritable, fmt.Errorf("keep the log that is there aside: %w", err))
		}
	}
	if err := l.mark(marker{Format: markerFormat, Installation: c.Installation, Copied: from.knownUntil(c)}); err != nil {
		return Placed{}, problem(ProblemUnwritable, err)
	}
	if _, err := l.replace(c); err != nil {
		return Placed{}, problem(ProblemUnwritable, err)
	}
	return res, nil
}

func (l *Log) compare(c Contents, setAside bool, now time.Time) (exists, keep bool, err error) {
	raw, err := readFile(l.root)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	var there Contents
	if err == nil {
		there, _, err = parse(raw)
	}
	switch {
	case err == nil && there.Installation == c.Installation:
		if there.Since >= c.Since && there.covers(c, now) {
			return true, true, nil
		}
		if c.covers(there, now) {
			return true, false, nil
		}
		return true, false, problem(ProblemDiverged, errors.New("the removals log there and the backup's are of one installation, and each may hold removals the other lacks"))
	case setAside:
		return true, false, nil
	case err != nil:
		return true, false, problem(ProblemInvalid, err)
	}
	return true, false, problem(ProblemOtherInstallation, errors.New("the removals log there belongs to another installation"))
}

func (c Contents) covers(other Contents, now time.Time) bool {
	if c.Last() < other.Last() {
		return false
	}
	held := make(map[int64]Record, len(c.Records))
	for _, r := range c.Records {
		held[r.Seq] = r
	}
	expired := now.Add(-Keep)
	for _, r := range other.Records {
		if held[r.Seq] == r || r.Seq <= c.Since && r.Time().Before(expired) {
			continue
		}
		return false
	}
	return true
}

func (l *Log) mark(m marker) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	const temp = MarkerName + ".new"
	_ = l.root.Remove(temp)
	f, err := l.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = l.root.Remove(temp)
		return err
	}
	if err := l.root.Rename(temp, MarkerName); err != nil {
		return err
	}
	return l.dir.Sync()
}
