package removals

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	FileName = "removals.log"
	tempName = "removals.log.new"
	maxSize  = 256 << 20
)

const Keep = 400 * 24 * time.Hour

type Problem string

const (
	ProblemMissing           Problem = "removals_log_missing"
	ProblemInvalid           Problem = "removals_log_invalid"
	ProblemTooShort          Problem = "removals_log_too_short"
	ProblemOtherInstallation Problem = "removals_log_other_installation"
)

type Error struct {
	Problem Problem
	err     error
}

func (e *Error) Error() string {
	if e.err == nil {
		return string(e.Problem)
	}
	return string(e.Problem) + ": " + e.err.Error()
}

func (e *Error) Unwrap() error { return e.err }

func problem(p Problem, err error) error { return &Error{Problem: p, err: err} }

func ProblemOf(err error) (Problem, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e.Problem, true
	}
	return "", false
}

func Read(dir string) (Contents, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return Contents{}, problem(ProblemMissing, errors.New("no removals log directory is configured"))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Contents{}, problem(ProblemMissing, err)
	}
	defer root.Close()
	raw, err := readFile(root)
	if errors.Is(err, fs.ErrNotExist) {
		return Contents{}, problem(ProblemMissing, err)
	}
	if err != nil {
		return Contents{}, problem(ProblemInvalid, err)
	}
	c, _, err := parse(raw)
	if err != nil {
		return Contents{}, problem(ProblemInvalid, err)
	}
	return c, nil
}

func readFile(root *os.Root) ([]byte, error) {
	info, err := root.Lstat(FileName)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the log isn't a regular file")
	}
	f, err := root.Open(FileName)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxSize {
		return nil, errors.New("the log is larger than any this version writes")
	}
	return raw, nil
}

func parse(raw []byte) (Contents, int, error) {
	end := bytes.LastIndexByte(raw, '\n') + 1
	lines := bytes.Split(raw[:end], []byte("\n"))
	if end == 0 || len(lines) < 2 {
		return Contents{}, 0, errors.New("the log has no header")
	}
	lines = lines[:len(lines)-1]
	var h header
	if err := strict(lines[0], &h); err != nil {
		return Contents{}, 0, fmt.Errorf("the log's header: %w", err)
	}
	if err := h.check(); err != nil {
		return Contents{}, 0, err
	}
	c := Contents{Installation: h.Installation, Since: h.Since}
	for i, line := range lines[1:] {
		var r Record
		if err := strict(line, &r); err != nil {
			return Contents{}, 0, fmt.Errorf("line %d: %w", i+2, err)
		}
		if err := r.check(); err != nil {
			return Contents{}, 0, fmt.Errorf("line %d: %w", i+2, err)
		}
		if r.Seq <= h.Since {
			return Contents{}, 0, fmt.Errorf("line %d: a record the header says was dropped", i+2)
		}
		c.Records = append(c.Records, r)
	}
	return c, end, nil
}

func strict(line []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("more than one value on a line")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data on a line")
	}
	return nil
}

func encodeLines(h header, recs []Record) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeLine(&buf, h); err != nil {
		return nil, err
	}
	for _, r := range recs {
		if err := writeLine(&buf, r); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func writeLine(buf *bytes.Buffer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	buf.Write(b)
	buf.WriteByte('\n')
	return nil
}

type Log struct {
	mu       sync.Mutex
	root     *os.Root
	dir      *os.File
	f        *os.File
	contents Contents
}

func Open(dir, installation string, counter int64) (*Log, Contents, error) {
	if !filepath.IsAbs(dir) {
		return nil, Contents{}, errors.New("the removals log directory isn't an absolute path")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, Contents{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, Contents{}, err
	}
	l := &Log{root: root}
	if l.dir, err = root.Open("."); err != nil {
		_ = root.Close()
		return nil, Contents{}, err
	}
	c, err := l.load(installation, counter)
	if err != nil {
		_ = l.Close()
		return nil, Contents{}, err
	}
	return l, c, nil
}

func (l *Log) load(installation string, counter int64) (Contents, error) {
	raw, err := readFile(l.root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return l.replace(Contents{Installation: installation, Since: counter})
	case err != nil:
		return Contents{}, problem(ProblemInvalid, err)
	}
	c, end, err := parse(raw)
	if err != nil {
		return Contents{}, problem(ProblemInvalid, err)
	}
	if c.Installation != installation {
		return Contents{}, problem(ProblemOtherInstallation, errors.New("the removals log belongs to another installation"))
	}
	if c.Since > counter {
		return Contents{}, problem(ProblemTooShort, errors.New("the removals log starts after this database: restore it with taskto restore"))
	}
	if counter > c.Last() {
		return l.replace(Contents{Installation: installation, Since: counter})
	}
	if l.f, err = l.root.OpenFile(FileName, os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
		return Contents{}, err
	}
	if end < len(raw) {
		if err := l.f.Truncate(int64(end)); err != nil {
			return Contents{}, err
		}
		if err := l.f.Sync(); err != nil {
			return Contents{}, err
		}
	}
	l.contents = c
	return c, nil
}

func (l *Log) replace(c Contents) (Contents, error) {
	raw, err := encodeLines(header{Format: logFormat, Installation: c.Installation, Since: c.Since}, c.Records)
	if err != nil {
		return Contents{}, err
	}
	_ = l.root.Remove(tempName)
	tmp, err := l.root.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Contents{}, err
	}
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = l.root.Remove(tempName)
		return Contents{}, err
	}
	if err := l.root.Rename(tempName, FileName); err != nil {
		return Contents{}, err
	}
	if err := l.dir.Sync(); err != nil {
		return Contents{}, err
	}
	if l.f != nil {
		_ = l.f.Close()
	}
	if l.f, err = l.root.OpenFile(FileName, os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
		return Contents{}, err
	}
	l.contents = c
	return c, nil
}

func (l *Log) Append(recs []Record) error {
	var buf bytes.Buffer
	for _, r := range recs {
		if err := r.check(); err != nil {
			return err
		}
		if err := writeLine(&buf, r); err != nil {
			return err
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return errors.New("the removals log is closed")
	}
	if _, err := l.f.Write(buf.Bytes()); err != nil {
		return err
	}
	if err := l.f.Sync(); err != nil {
		return err
	}
	l.contents.Records = append(l.contents.Records, recs...)
	return nil
}

func (l *Log) Compact(now time.Time) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-Keep)
	c := Contents{Installation: l.contents.Installation, Since: l.contents.Since}
	for _, r := range l.contents.Records {
		if r.Time().Before(cutoff) {
			c.Since = max(c.Since, r.Seq)
		}
	}
	dropped := 0
	for _, r := range l.contents.Records {
		if r.Seq > c.Since {
			c.Records = append(c.Records, r)
		} else {
			dropped++
		}
	}
	if dropped == 0 {
		return 0, nil
	}
	if _, err := l.replace(c); err != nil {
		return 0, err
	}
	return dropped, nil
}

func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var errs []error
	if l.f != nil {
		errs = append(errs, l.f.Close())
		l.f = nil
	}
	if l.dir != nil {
		errs = append(errs, l.dir.Close())
		l.dir = nil
	}
	if l.root != nil {
		errs = append(errs, l.root.Close())
		l.root = nil
	}
	return errors.Join(errs...)
}
