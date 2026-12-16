package cliworker

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
)

var (
	ErrFilesMissing = errors.New("the working folder isn't there")
	ErrFilesInvalid = errors.New("the working folder's request or stream is invalid")
	ErrFilesLimit   = errors.New("the working folder is over a limit")
	ErrFilesTimeout = errors.New("the working folder's call took too long")
	ErrFilesForeign = errors.New("the working folder holds files that aren't this conversation's")
)

var filesCodes = map[string]error{
	"files_missing": ErrFilesMissing,
	"files_invalid": ErrFilesInvalid,
	"files_limit":   ErrFilesLimit,
	"files_timeout": ErrFilesTimeout,
	"files_foreign": ErrFilesForeign,
}

type FileLimits struct {
	Files   int   `json:"files"`
	Bytes   int64 `json:"bytes"`
	File    int64 `json:"file"`
	Seconds int   `json:"seconds"`
}

func DefaultFileLimits() FileLimits {
	return FileLimits{Files: 5000, Bytes: 512 << 20, File: 100 << 20, Seconds: 120}
}

const (
	maxLimitFiles   = 7000
	maxLimitBytes   = 64 << 30
	maxLimitSeconds = 900
	maxManifest     = 16 << 20
	maxRemovalLine  = 8 << 20
	entryPrefix     = "f/"
	reportEntry     = "r"
)

func (l FileLimits) check() error {
	if l.Files <= 0 || l.Files > maxLimitFiles || l.Bytes <= 0 || l.Bytes > maxLimitBytes ||
		l.File <= 0 || l.File > l.Bytes || l.Seconds <= 0 || l.Seconds > maxLimitSeconds {
		return errors.New("invalid limits")
	}
	return nil
}

func (l FileLimits) timeout() time.Duration { return time.Duration(l.Seconds) * time.Second }

type FileState struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
	MTime  int64  `json:"mtime,omitempty"`
}

type SkipReason string

const (
	SkipLink       SkipReason = "link"
	SkipNotRegular SkipReason = "not_regular"
	SkipHardLinked SkipReason = "hard_linked"
	SkipTooLarge   SkipReason = "too_large"
	SkipOverCount  SkipReason = "over_count"
	SkipOverTotal  SkipReason = "over_total"
	SkipUnreadable SkipReason = "unreadable"
	SkipBadName    SkipReason = "bad_name"
)

type Skipped struct {
	Path   string     `json:"path"`
	Reason SkipReason `json:"reason"`
}

type CollectReport struct {
	Gone      []string  `json:"gone"`
	Skipped   []Skipped `json:"skipped"`
	Truncated bool      `json:"truncated,omitempty"`
}

type PutResult struct {
	Written []FileState `json:"written"`
}

type filesError struct {
	code string
	err  error
}

func (e filesError) Error() string { return e.code + ": " + e.err.Error() }

func (e filesError) Unwrap() error { return filesCodes[e.code] }

func filesErr(code string, format string, args ...any) error {
	return filesError{code: code, err: fmt.Errorf(format, args...)}
}

func checkFilePath(p string) error {
	if !utf8.ValidString(p) {
		return errors.New("not valid UTF-8")
	}
	if err := access.CheckName(p); err != nil {
		return err
	}
	if len(p) > knowledge.MaxPathLen {
		return errors.New("too long")
	}
	elems := strings.Split(p, "/")
	if len(elems) > knowledge.MaxDepth {
		return errors.New("too deep")
	}
	for _, e := range elems {
		if len(e) > knowledge.MaxNameLen {
			return errors.New("a name is too long")
		}
	}
	return nil
}

func entryPath(name string) (string, error) {
	p, ok := strings.CutPrefix(name, entryPrefix)
	if !ok {
		return "", fmt.Errorf("entry %q isn't a file", name)
	}
	if err := checkFilePath(p); err != nil {
		return "", fmt.Errorf("entry %q: %w", name, err)
	}
	return p, nil
}
