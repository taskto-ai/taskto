//go:build unix

package cliworker

import (
	"archive/tar"
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	writeNewFlags = os.O_WRONLY | os.O_CREATE | os.O_EXCL | syscall.O_NOFOLLOW
	readFlags     = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
)

func hardLinked(info fs.FileInfo) bool {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Nlink > 1
	}
	return false
}

const racyMargin = 2 * time.Second

var errNotDirectory = errors.New("not a directory")

var errChanged = errors.New("changed while it was opened")

var errTruncated = errors.New("the walk stopped at a limit")

func runFilesOp(req helperRequest, layout Layout, stdin *os.File, stdout io.Writer) error {
	if req.Conversation <= 0 {
		return filesErr("files_invalid", "invalid conversation")
	}
	if err := unprivileged(req); err != nil {
		return err
	}
	setUmask(0o077)
	if req.Op == "filesexpire" {
		return expireData(req, layout, stdout)
	}
	if req.HeldDir {
		return runHeldFilesOp(req, stdin, stdout)
	}
	if req.Op == "filesput" {
		if _, err := layout.Ensure(req.Home); err != nil {
			return err
		}
	}
	home, err := os.OpenRoot(layout.Home(req.Home).Root)
	if err != nil {
		return missing(err)
	}
	defer home.Close()
	switch req.Op {
	case "filesremove":
		return missing(filesRemove(home, req.Conversation))
	case "filesput", "filescollect":
	default:
		return fmt.Errorf("unknown op %q", req.Op)
	}
	if req.FileLimits == nil || req.FileLimits.check() != nil {
		return filesErr("files_invalid", "invalid limits")
	}
	if req.Op == "filesput" {
		conv, closeConv, err := descendAll(home, conversationDirs(req.Conversation), true, false)
		if err != nil {
			return missing(err)
		}
		defer closeConv()
		return putCopy(conv, req, stdin, stdout)
	}
	files, closeFiles, err := openFilesDir(home, req.Conversation, false)
	if err != nil {
		return missing(err)
	}
	defer closeFiles()
	return filesCollect(files, stdin, *req.FileLimits, stdout)
}

func heldConversation() (*os.Root, error) {
	f := os.NewFile(uintptr(workFD), "work")
	defer f.Close()
	if err := f.Chdir(); err != nil {
		return nil, err
	}
	return os.OpenRoot(".")
}

func runHeldFilesOp(req helperRequest, stdin *os.File, stdout io.Writer) error {
	conv, err := heldConversation()
	if err != nil {
		return missing(err)
	}
	defer conv.Close()
	switch req.Op {
	case "filesremove":
		return missing(filesRemoveIn(conv))
	case "filesput", "filescollect":
	default:
		return fmt.Errorf("unknown op %q", req.Op)
	}
	if req.FileLimits == nil || req.FileLimits.check() != nil {
		return filesErr("files_invalid", "invalid limits")
	}
	if req.Op == "filesput" {
		return putCopy(conv, req, stdin, stdout)
	}
	files, closeFiles, err := descendAll(conv, []string{"files"}, false, false)
	if err != nil {
		return missing(err)
	}
	defer closeFiles()
	return filesCollect(files, stdin, *req.FileLimits, stdout)
}

func putCopy(conv *os.Root, req helperRequest, stdin io.Reader, stdout io.Writer) error {
	files, closeFiles, err := openCopy(conv, req.Expiry.CopyKey, req.Expiry.Adopt)
	if err != nil {
		return missing(err)
	}
	defer closeFiles()
	return filesPut(files, stdin, *req.FileLimits, stdout)
}

func missing(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotDirectory) || errors.Is(err, errChanged) {
		return filesErr("files_missing", "the working folder isn't there")
	}
	return err
}

func conversationDirs(conversation int64) []string {
	return []string{"work", "c" + strconv.FormatInt(conversation, 10)}
}

func openFilesDir(home *os.Root, conversation int64, create bool) (*os.Root, func(), error) {
	return descendAll(home, append(conversationDirs(conversation), "files"), create, false)
}

func descendAll(root *os.Root, elems []string, create, replace bool) (*os.Root, func(), error) {
	cur := root
	for _, e := range elems {
		next, err := descend(cur, e, create, replace)
		if cur != root {
			cur.Close()
		}
		if err != nil {
			return nil, nil, err
		}
		cur = next
	}
	if cur == root {
		return root, func() {}, nil
	}
	return cur, func() { cur.Close() }, nil
}

func makeDir(parent *os.Root, name string, replace bool) (fs.FileInfo, error) {
	if replace {
		if err := parent.RemoveAll(name); err != nil {
			return nil, err
		}
	}
	if err := parent.Mkdir(name, 0o700); err != nil {
		return nil, err
	}
	return parent.Lstat(name)
}

func descend(parent *os.Root, name string, create, replace bool) (*os.Root, error) {
	before, err := parent.Lstat(name)
	if create && (errors.Is(err, fs.ErrNotExist) || (replace && err == nil && !before.IsDir())) {
		before, err = makeDir(parent, name, err == nil)
	}
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errNotDirectory
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err != nil || !os.SameFile(before, opened) {
		child.Close()
		return nil, errChanged
	}
	return child, nil
}

func splitDir(p string) []string {
	dir, _ := path.Split(p)
	if dir == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(dir, "/"), "/")
}

func removeEntry(files *os.Root, p string) error {
	parent, closeParent, err := descendAll(files, splitDir(p), false, false)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotDirectory) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeParent()
	return removeAll(parent, path.Base(p))
}

func removeAll(parent *os.Root, name string) error {
	err := parent.RemoveAll(name)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if dir, derr := descend(parent, name, false, false); derr == nil {
		openTree(dir)
		dir.Close()
	}
	return parent.RemoveAll(name)
}

func openTree(dir *os.Root) {
	_ = dir.Chmod(".", 0o700)
	f, err := dir.Open(".")
	if err != nil {
		return
	}
	entries, _ := f.ReadDir(-1)
	f.Close()
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if child, err := descend(dir, e.Name(), false, false); err == nil {
			openTree(child)
			child.Close()
		}
	}
}

func filesRemove(home *os.Root, conversation int64) error {
	conv, closeConv, err := descendAll(home, conversationDirs(conversation), false, false)
	if err != nil {
		return err
	}
	defer closeConv()
	return filesRemoveIn(conv)
}

func filesRemoveIn(conv *os.Root) error {
	if _, err := conv.Lstat("files"); err != nil {
		return err
	}
	return removeAll(conv, "files")
}

func filesPut(files *os.Root, stdin io.Reader, lim FileLimits, stdout io.Writer) error {
	in := bufio.NewReaderSize(stdin, maxRemovalLine)
	line, err := in.ReadSlice('\n')
	if err != nil {
		return filesErr("files_invalid", "reading the removals: %v", err)
	}
	var removals struct {
		Remove []string `json:"remove"`
	}
	if err := json.Unmarshal(line, &removals); err != nil {
		return filesErr("files_invalid", "reading the removals: %v", err)
	}
	for _, p := range removals.Remove {
		if err := checkFilePath(p); err != nil {
			return filesErr("files_invalid", "removal %q: %v", p, err)
		}
		if err := removeEntry(files, p); err != nil {
			return fmt.Errorf("removing %q: %w", p, err)
		}
	}
	res := PutResult{Written: []FileState{}}
	tr := tar.NewReader(in)
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return filesErr("files_invalid", "reading the tar stream: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return filesErr("files_invalid", "entry %q isn't a regular file", hdr.Name)
		}
		p, err := entryPath(hdr.Name)
		if err != nil {
			return filesErr("files_invalid", "%v", err)
		}
		if len(res.Written) >= lim.Files || hdr.Size < 0 || hdr.Size > lim.File {
			return filesErr("files_limit", "entry %q is over a limit", hdr.Name)
		}
		state, err := putFile(files, p, tr, lim.File)
		if err != nil {
			return err
		}
		if total += state.Size; total > lim.Bytes {
			return filesErr("files_limit", "the stream is over %d bytes", lim.Bytes)
		}
		res.Written = append(res.Written, state)
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(res)
}

func putFile(files *os.Root, p string, src io.Reader, limit int64) (FileState, error) {
	parent, closeParent, err := descendAll(files, splitDir(p), true, true)
	if err != nil {
		return FileState{}, fmt.Errorf("making the folders of %q: %w", p, err)
	}
	defer closeParent()
	leaf := path.Base(p)
	if err := removeAll(parent, leaf); err != nil {
		return FileState{}, fmt.Errorf("replacing %q: %w", p, err)
	}
	f, err := parent.OpenFile(leaf, writeNewFlags, 0o600)
	if err != nil {
		return FileState{}, fmt.Errorf("creating %q: %w", p, err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, limit+1))
	closeErr := f.Close()
	if err == nil && n > limit {
		err = filesErr("files_limit", "%q is over %d bytes", p, limit)
	}
	if err == nil {
		err = closeErr
	}
	past := time.Now().Add(-racyMargin)
	if err == nil {
		err = parent.Chtimes(leaf, past, past)
	}
	var info fs.FileInfo
	if err == nil {
		info, err = parent.Lstat(leaf)
	}
	if err != nil {
		_ = parent.Remove(leaf)
		return FileState{}, err
	}
	return FileState{Path: p, Size: n, SHA256: hex.EncodeToString(h.Sum(nil)), MTime: info.ModTime().UnixNano()}, nil
}

type collector struct {
	lim      FileLimits
	manifest map[string]FileState
	seen     map[string]bool
	tw       *tar.Writer
	report   CollectReport
	files    int
	entries  int
	total    int64
}

func filesCollect(files *os.Root, stdin io.Reader, lim FileLimits, stdout io.Writer) error {
	var in struct {
		Files []FileState `json:"files"`
	}
	dec := json.NewDecoder(io.LimitReader(stdin, maxManifest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || len(in.Files) > maxLimitFiles {
		return filesErr("files_invalid", "reading the manifest")
	}
	c := &collector{lim: lim, manifest: map[string]FileState{}, seen: map[string]bool{}, report: CollectReport{Gone: []string{}, Skipped: []Skipped{}}}
	for _, f := range in.Files {
		if err := checkFilePath(f.Path); err != nil {
			return filesErr("files_invalid", "manifest path %q: %v", f.Path, err)
		}
		c.manifest[f.Path] = f
	}
	bw := bufio.NewWriterSize(stdout, 64<<10)
	c.tw = tar.NewWriter(bw)
	err := c.walk(files, "")
	switch {
	case errors.Is(err, errTruncated):
		c.report.Truncated = true
	case err != nil:
		return err
	default:
		for p := range c.manifest {
			if !c.seen[p] {
				c.report.Gone = append(c.report.Gone, p)
			}
		}
		slices.Sort(c.report.Gone)
	}
	body, err := json.Marshal(c.report)
	if err != nil {
		return err
	}
	if err := c.tw.WriteHeader(&tar.Header{Name: reportEntry, Typeflag: tar.TypeReg, Size: int64(len(body)), Mode: 0o600}); err != nil {
		return err
	}
	if _, err := c.tw.Write(body); err != nil {
		return err
	}
	if err := c.tw.Close(); err != nil {
		return err
	}
	return bw.Flush()
}

func (c *collector) skip(p string, reason SkipReason) {
	c.report.Skipped = append(c.report.Skipped, Skipped{Path: p, Reason: reason})
}

func (c *collector) keep(prefix string) {
	for p := range c.manifest {
		if strings.HasPrefix(p, prefix) {
			c.seen[p] = true
		}
	}
}

func (c *collector) skipTree(rel string, reason SkipReason) {
	c.skip(rel, reason)
	c.seen[rel] = true
	c.keep(rel + "/")
}

func readNames(dir *os.Root, limit int) ([]fs.DirEntry, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	all, err := f.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(all) > limit {
		return nil, errTruncated
	}
	slices.SortFunc(all, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return all, nil
}

func (c *collector) unreadable(prefix string) error {
	if prefix == "" {
		return filesErr("files_missing", "the working folder can't be read")
	}
	c.skipTree(strings.TrimSuffix(prefix, "/"), SkipUnreadable)
	return nil
}

func (c *collector) walk(dir *os.Root, prefix string) error {
	entries, err := readNames(dir, c.lim.Files*4)
	if errors.Is(err, errTruncated) {
		return err
	}
	if err != nil {
		return c.unreadable(prefix)
	}
	for _, e := range entries {
		name, rel := e.Name(), prefix+e.Name()
		if rel == copyMark && e.Type().IsRegular() {
			continue
		}
		if c.entries++; c.entries > c.lim.Files*4 {
			c.skip(rel, SkipOverCount)
			return errTruncated
		}
		if checkFilePath(rel) != nil {
			c.skip(rel, SkipBadName)
			continue
		}
		info, err := dir.Lstat(name)
		switch {
		case err != nil:
			c.skipTree(rel, SkipUnreadable)
		case info.Mode()&fs.ModeSymlink != 0:
			c.skipTree(rel, SkipLink)
		case info.IsDir():
			if err := c.subdir(dir, name, rel); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			if err := c.file(dir, name, rel, info); err != nil {
				return err
			}
		default:
			c.skipTree(rel, SkipNotRegular)
		}
	}
	return nil
}

func (c *collector) subdir(dir *os.Root, name, rel string) error {
	child, err := descend(dir, name, false, false)
	if err != nil {
		c.skipTree(rel, SkipUnreadable)
		return nil
	}
	defer child.Close()
	return c.walk(child, rel+"/")
}

func (c *collector) file(dir *os.Root, name, rel string, info fs.FileInfo) error {
	c.seen[rel] = true
	if hardLinked(info) {
		c.skip(rel, SkipHardLinked)
		return nil
	}
	if c.files++; c.files > c.lim.Files {
		c.skip(rel, SkipOverCount)
		return errTruncated
	}
	if info.Size() > c.lim.File {
		c.skip(rel, SkipTooLarge)
		return nil
	}
	want, known := c.manifest[rel]
	if known && want.MTime != 0 && want.Size == info.Size() && want.MTime == info.ModTime().UnixNano() {
		return nil
	}
	f, err := dir.OpenFile(name, readFlags, 0)
	if err != nil {
		c.skip(rel, SkipUnreadable)
		return nil
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || hardLinked(opened) {
		c.skip(rel, SkipNotRegular)
		return nil
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, c.lim.File+1))
	switch {
	case err != nil:
		c.skip(rel, SkipUnreadable)
		return nil
	case n > c.lim.File:
		c.skip(rel, SkipTooLarge)
		return nil
	case c.total+n > c.lim.Bytes:
		c.skip(rel, SkipOverTotal)
		return nil
	}
	c.total += n
	if known && want.Size == n && strings.EqualFold(want.SHA256, hex.EncodeToString(h.Sum(nil))) {
		return nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		c.skip(rel, SkipUnreadable)
		return nil
	}
	hdr := &tar.Header{Name: entryPrefix + rel, Typeflag: tar.TypeReg, Size: n, Mode: 0o600, ModTime: opened.ModTime(), Format: tar.FormatPAX}
	if err := c.tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := io.CopyN(c.tw, f, n); err != nil {
		return fmt.Errorf("reading %q again: %w", rel, err)
	}
	return nil
}
