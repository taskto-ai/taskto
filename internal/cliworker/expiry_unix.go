//go:build unix

package cliworker

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/cliowner"
)

const copyMark = access.ManagedDir

func claimCopy(files *os.Root, key string, adopt bool) error {
	if !cliowner.IsIdentity(key) {
		return ErrFilesInvalid
	}
	f, err := openSingle(files, copyMark)
	if err == nil {
		defer f.Close()
		held, err := io.ReadAll(io.LimitReader(f, 33))
		if err == nil && string(held) != key {
			err = filesErr("files_foreign", "the working folder's marker is another conversation's")
		}
		return err
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := readNames(files, 0); err != nil && !adopt {
		return filesErr("files_foreign", "the working folder has files and no marker")
	}
	if f, err = files.OpenFile(copyMark, writeNewFlags, 0o600); err != nil {
		return err
	}
	_, err = f.WriteString(key)
	return errors.Join(err, f.Close())
}

func openCopy(conv *os.Root, key string, adopt bool) (*os.Root, func(), error) {
	for aside := false; ; aside = true {
		files, err := descend(conv, "files", !adopt, false)
		if err != nil {
			return nil, nil, err
		}
		if key != "" {
			err = claimCopy(files, key, adopt)
		}
		if err == nil {
			return files, func() { files.Close() }, nil
		}
		files.Close()
		if !errors.Is(err, ErrFilesForeign) || adopt || aside {
			return nil, nil, err
		}
		if err := conv.Rename("files", "files.unowned-"+strconv.FormatInt(time.Now().UnixNano(), 36)); err != nil {
			return nil, nil, err
		}
	}
}

type transcriptScan struct{ dirCap, budget, skipped int }

func expireData(req helperRequest, layout Layout, stdout io.Writer) error {
	x := req.Expiry
	if !x.Valid() {
		return ErrFilesInvalid
	}
	if req.HeldDir {
		conv, err := heldConversation()
		if err != nil {
			return err
		}
		defer conv.Close()
		return expireCopy(conv, x.CopyKey)
	}
	dirs := layout.Home(req.Home)
	home, err := openUnlinked(layout.Root, dirs.Root)
	if err != nil {
		return absentOK(err)
	}
	defer home.Close()
	if x.CopyKey != "" {
		conv, closeConv, err := descendAll(home, conversationDirs(req.Conversation), false, false)
		if err != nil {
			return absentOK(err)
		}
		defer closeConv()
		return expireCopy(conv, x.CopyKey)
	}
	cwd := req.ExpiryDir
	if cwd == "" {
		cwd = dirs.Conversation(req.Conversation)
	}
	sub, depth := "projects", 1
	if x.CLI == Codex {
		sub, depth = "sessions", 3
	}
	dir, closeDir, err := descendAll(home, []string{"config", filepath.Base(dirs.ConfigOf(x.CLI, x.Slot)), sub}, false, false)
	if err != nil {
		return absentOK(err)
	}
	defer closeDir()
	scan := &transcriptScan{dirCap: 100000, budget: 1000000}
	if err := x.expireTranscripts(dir, cwd, depth, scan); err != nil {
		return err
	}
	_, err = fmt.Fprint(stdout, scan.skipped)
	return err
}

func absentOK(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func expireCopy(conv *os.Root, key string) error {
	if !cliowner.IsIdentity(key) {
		return ErrFilesInvalid
	}
	files, err := descend(conv, "files", false, false)
	if err != nil {
		return absentOK(err)
	}
	defer files.Close()
	f, err := openSingle(files, copyMark)
	if err != nil {
		return absentOK(err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil || string(b) != key {
		return err
	}
	entries, err := readNames(files, 4*maxLimitFiles)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() != copyMark {
			if err := removeAll(files, e.Name()); err != nil {
				return err
			}
		}
	}
	if err := removeSingle(files, copyMark, f); err != nil {
		return err
	}
	before, err := files.Stat(".")
	if err != nil {
		return err
	}
	cur, err := conv.Lstat("files")
	if err != nil || !os.SameFile(before, cur) {
		return errChanged
	}
	return conv.Remove("files")
}

func openSingle(parent *os.Root, name string) (*os.File, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || hardLinked(info) {
		return nil, errChanged
	}
	f, err := parent.OpenFile(name, readFlags, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || hardLinked(opened) {
		f.Close()
		return nil, errChanged
	}
	return f, nil
}

func removeSingle(parent *os.Root, name string, f *os.File) error {
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	current, err := parent.Lstat(name)
	if err != nil || !os.SameFile(current, opened) || hardLinked(current) {
		return errChanged
	}
	return parent.Remove(name)
}

func datePart(name string, depth int) bool {
	length := 2
	if depth == 3 {
		length = 4
	}
	return len(name) == length && strings.Trim(name, "0123456789") == ""
}

var rolloutName = regexp.MustCompile(`^rollout-[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}-[0-9]{2}-[0-9]{2}-$`)

func (s *transcriptScan) list(dir *os.Root) ([]fs.DirEntry, bool) {
	limit := max(min(s.dirCap, s.budget), 0)
	entries, err := readNames(dir, limit)
	if err == nil {
		s.budget -= len(entries)
		return entries, true
	}
	if errors.Is(err, errTruncated) {
		s.budget -= limit
	}
	s.skipped++
	return nil, false
}

func (x Expiry) expireTranscripts(dir *os.Root, cwd string, depth int, scan *transcriptScan) error {
	if depth == 0 && x.CLI == Claude {
		return x.expireNamed(dir, x.Session+".jsonl", cwd, scan)
	}
	entries, ok := scan.list(dir)
	if !ok {
		return nil
	}
	for _, entry := range entries {
		name := entry.Name()
		if depth > 0 {
			if !entry.IsDir() || (x.CLI == Codex && !datePart(name, depth)) {
				continue
			}
			sub, err := descend(dir, name, false, false)
			if err != nil {
				scan.skipped++
				continue
			}
			err = x.expireTranscripts(sub, cwd, depth-1, scan)
			sub.Close()
			if err != nil {
				return err
			}
			continue
		}
		prefix, ok := strings.CutSuffix(name, x.Session+".jsonl")
		if !ok || !rolloutName.MatchString(prefix) {
			continue
		}
		if err := x.expireNamed(dir, name, cwd, scan); err != nil {
			return err
		}
	}
	return nil
}

func (x Expiry) expireNamed(dir *os.Root, name, cwd string, scan *transcriptScan) error {
	err := x.expireTranscript(dir, name, cwd)
	if errors.Is(err, errChanged) {
		scan.skipped++
		return nil
	}
	return absentOK(err)
}

func ranIn(dir, conversation string) bool {
	return dir == conversation || dir == conversation+apartSuffix
}

func (x Expiry) expireTranscript(dir *os.Root, name, cwd string) error {
	f, err := openSingle(dir, name)
	if err != nil {
		return err
	}
	defer f.Close()
	scan := bufio.NewScanner(io.LimitReader(f, 2<<20))
	scan.Buffer(nil, 1<<20)
	for scan.Scan() {
		var rec struct {
			Type    string `json:"type"`
			Session string `json:"sessionId"`
			Cwd     string `json:"cwd"`
			Payload struct {
				ID  string `json:"id"`
				Cwd string `json:"cwd"`
			} `json:"payload"`
		}
		if checkKeys(scan.Bytes(), nil) != nil || json.Unmarshal(scan.Bytes(), &rec) != nil {
			return nil
		}
		if x.CLI == Codex {
			if rec.Type != "session_meta" || rec.Payload.ID != x.Session || !ranIn(rec.Payload.Cwd, cwd) {
				return nil
			}
		} else {
			if rec.Type != "user" && rec.Type != "assistant" {
				continue
			}
			if rec.Session != x.Session || !ranIn(rec.Cwd, cwd) {
				return nil
			}
		}
		return removeSingle(dir, name, f)
	}
	if errors.Is(scan.Err(), bufio.ErrTooLong) {
		return nil
	}
	return scan.Err()
}
