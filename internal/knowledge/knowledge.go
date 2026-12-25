package knowledge

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/db/dbguard"
	"taskto.ai/taskto/internal/secretscan"
	"taskto.ai/taskto/internal/whiteboard/scene"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

const (
	DefaultMaxFileSize = 2 << 30
	DefaultMaxRepoSize = 1 << 30
)

const (
	MaxDepth            = 16
	MaxPathLen          = 1024
	MaxNameLen          = 255
	MaxListLimit        = 1000
	DefaultListLimit    = 200
	MaxHistoryLimit     = 200
	DefaultHistoryLimit = 50
	MaxMessageLen       = 200
)

type Options struct {
	MaxFileSize        int64
	LargeFileSize      int64
	MaxRepoSize        int64
	MaxUnversionedSize int64
}

var (
	ErrInvalid     = errors.New("invalid request")
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("conflict")
	ErrTooLarge    = errors.New("file too large")
	ErrRepoFull    = errors.New("the space's knowledge base is full")
	ErrReadOnly    = errors.New("you can only read this space")
	ErrSecretFound = errors.New("the upload holds what looks like a secret")

	ErrSpaceRemoved = fmt.Errorf("%w: the space was removed", access.ErrNotFound)

	errNoRepo = fmt.Errorf("%w: this space has no documents yet", ErrNotFound)
)

type codedError struct {
	error
	code   apierr.Code
	params apierr.Params
}

func (e *codedError) Unwrap() error { return e.error }

func errorf(code apierr.Code, params apierr.Params, format string, args ...any) error {
	return &codedError{error: fmt.Errorf(format, args...), code: code, params: params}
}

func pathParams(name string) apierr.Params { return apierr.Params{"path": name} }

type Author struct {
	Name  string
	Email string
	Agent string
}

type Entry struct {
	Path      string `json:"path"`
	Version   string `json:"version"`
	Size      int64  `json:"size"`
	Versioned bool   `json:"versioned"`
}

type Doc struct {
	Entry
	Content []byte
}

type Page struct {
	Docs []Entry `json:"docs"`
	Next string  `json:"next,omitempty"`
}

type Person struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type Commit struct {
	Commit    string `json:"commit"`
	Author    Person `json:"author"`
	Agent     string `json:"agent,omitempty"`
	Time      string `json:"time"`
	Message   string `json:"message"`
	Version   string `json:"version,omitempty"`
	Change    string `json:"change,omitempty"`
	Versioned *bool  `json:"versioned,omitempty"`
}

type History struct {
	Commits []Commit `json:"commits"`
	Next    string   `json:"next,omitempty"`
}

type Result struct {
	Commit         string               `json:"commit"`
	Doc            *Entry               `json:"doc,omitempty"`
	SecretFindings []secretscan.Finding `json:"secret_findings,omitempty"`
}

type Store struct {
	cursorKey [32]byte
	dataDir   string
	opts      atomic.Pointer[Options]

	mu     sync.Mutex
	spaces map[int64]*spaceState

	onChange []func(access.Space)
	onCommit []func(access.Space, []Change)

	quota func(sp access.Space, adding int64) (release func(), err error)

	afterMeasure func(sp access.Space)

	duringMeasure func(sp access.Space)

	spaceExists func(ctx context.Context, sp access.Space) (bool, error)

	beforeLock func(sp access.Space)

	removed          func(sp access.Space, path string) error
	removedBatch     func(sp access.Space, paths []string) error
	documentIdentity func(context.Context, access.Space, string) (string, error)

	marks PathMarks

	whiteboards Whiteboards

	audit audit.Execer

	uploadScan func(ctx context.Context, sp access.Space) (secretscan.Mode, error)

	legalHold func(sp access.Space) (bool, error)
}

type PathMarks interface {
	CopyUnder(sp access.Space, from, to string) (intoPrivate bool, err error)
	DropUnder(sp access.Space, from string, keep *Mark)
}

type Whiteboards interface {
	KeepImages(sp access.Space, path, version string, content []byte, movedFrom string) error
	ForgetImages(sp access.Space, path string, content []byte) error
	SettleBoard(ctx context.Context, sp access.Space, path, base string) (settled string)
}

type Mark struct{ Folder bool }

type spaceState struct {
	mu         sync.RWMutex
	size       int64
	anc        ancestry
	unv        int64
	removed    bool
	removedGen int64
	lastGen    atomic.Int64

	cacheMu sync.Mutex
	cache   usageCache
}

func New(dataDir string, opts Options) *Store {
	s := &Store{
		dataDir:      dataDir,
		spaces:       map[int64]*spaceState{},
		removed:      func(access.Space, string) error { return nil },
		removedBatch: func(access.Space, []string) error { return nil },
	}
	if _, err := rand.Read(s.cursorKey[:]); err != nil {
		panic(err)
	}
	s.SetLimits(opts)
	return s
}

const MaxLimit = 1 << 50

func normalize(opts Options) Options {
	if opts.MaxFileSize <= 0 {
		opts.MaxFileSize = DefaultMaxFileSize
	}
	if opts.MaxRepoSize <= 0 {
		opts.MaxRepoSize = DefaultMaxRepoSize
	}
	if opts.LargeFileSize <= 0 {
		opts.LargeFileSize = DefaultLargeFileSize
	}
	if opts.MaxUnversionedSize <= 0 {
		opts.MaxUnversionedSize = DefaultMaxUnversionedSize
	}
	opts.MaxFileSize = min(opts.MaxFileSize, MaxLimit)
	opts.MaxRepoSize = min(opts.MaxRepoSize, MaxLimit)
	opts.MaxUnversionedSize = min(opts.MaxUnversionedSize, MaxLimit)
	opts.LargeFileSize = min(opts.LargeFileSize, opts.MaxFileSize)
	return opts
}

func (s *Store) SetLimits(opts Options) {
	opts = normalize(opts)
	s.opts.Store(&opts)
}

func (s *Store) limits() Options { return *s.opts.Load() }

func (s *Store) MaxFileSize() int64 { return s.limits().MaxFileSize }

func (s *Store) SetSpaceCheck(exists func(ctx context.Context, sp access.Space) (bool, error)) {
	s.spaceExists = exists
}

func (s *Store) SetAudit(x audit.Execer) { s.audit = x }

func (s *Store) SetRemovalLog(record func(sp access.Space, path string) error) {
	s.removed = record
	s.removedBatch = nil
}

func (s *Store) SetRemovalBatch(record func(sp access.Space, paths []string) error) {
	s.removedBatch = record
}

func (s *Store) SetDocumentIdentity(identify func(context.Context, access.Space, string) (string, error)) {
	s.documentIdentity = identify
}

func (s *Store) SetPathMarks(m PathMarks) { s.marks = m }

func (s *Store) SetWhiteboards(w Whiteboards) { s.whiteboards = w }

func (s *Store) settle(sp access.Space, path, base string) string {
	if s.whiteboards == nil {
		return base
	}
	return s.whiteboards.SettleBoard(context.Background(), sp, path, base)
}

func CheckPath(name string) error { return checkPath(name) }

func (s *Store) markCopy(sp access.Space, from, to string) (bool, error) {
	if s.marks == nil {
		return false, nil
	}
	return s.marks.CopyUnder(sp, from, to)
}

func (s *Store) markDrop(sp access.Space, from string, keep *Mark) {
	if s.marks != nil {
		s.marks.DropUnder(sp, from, keep)
	}
}

func (s *Store) admit(ctx context.Context, st *spaceState, sp access.Space) error {
	if err := st.refuses(sp); err != nil {
		return err
	}
	if err := s.rowExists(ctx, sp); err != nil {
		return err
	}
	st.serve(sp.Generation)
	return nil
}

func (st *spaceState) refuses(sp access.Space) error {
	if st.removed && (st.removedGen == 0 || sp.Generation == 0 || sp.Generation == st.removedGen) {
		return ErrSpaceRemoved
	}
	return nil
}

func (s *Store) rowExists(ctx context.Context, sp access.Space) error {
	ok, err := s.hasRow(ctx, sp)
	if err == nil && !ok {
		return ErrSpaceRemoved
	}
	return err
}

const rowCheckLimit = 30 * time.Second

func (s *Store) hasRow(ctx context.Context, sp access.Space) (bool, error) {
	dbguard.WillConnect()
	if s.spaceExists == nil {
		return true, nil
	}
	ctx, cancel := context.WithTimeout(ctx, rowCheckLimit)
	defer cancel()
	return s.spaceExists(ctx, sp)
}

func (st *spaceState) serve(g int64) {
	for last := st.lastGen.Load(); g > last; last = st.lastGen.Load() {
		if st.lastGen.CompareAndSwap(last, g) {
			return
		}
	}
}

func (s *Store) refusedIfRemoved(ctx context.Context, sp access.Space, err error) error {
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	st := s.lockSpace(sp, false, false)
	defer st.mu.RUnlock()
	if refused := s.admit(ctx, st, sp); refused != nil {
		return refused
	}
	return err
}

func (s *Store) lockSpace(sp access.Space, write, hook bool) *spaceState {
	for {
		st := s.state(sp.ID)
		if hook && s.beforeLock != nil {
			s.beforeLock(sp)
		}
		if write {
			st.mu.Lock()
		} else {
			st.mu.RLock()
		}
		s.mu.Lock()
		current := s.spaces[sp.ID] == st
		s.mu.Unlock()
		if current {
			if write {
				st.touch()
			}
			return st
		}
		if write {
			st.mu.Unlock()
		} else {
			st.mu.RUnlock()
		}
	}
}

func (s *Store) state(spaceID int64) *spaceState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.spaces[spaceID]
	if !ok {
		st = &spaceState{size: -1, unv: -1}
		s.spaces[spaceID] = st
	}
	return st
}

func (s *Store) List(ctx context.Context, sp access.Space, prefix, after string, limit int) (Page, error) {
	return s.ListAt(ctx, sp, "", prefix, after, limit)
}

func (s *Store) ListAt(ctx context.Context, sp access.Space, at, prefix, after string, limit int) (Page, error) {
	if prefix != "" {
		if err := checkPath(prefix); err != nil {
			return Page{}, err
		}
	}
	limit, err := pageLimit(limit, DefaultListLimit, MaxListLimit)
	if err != nil {
		return Page{}, err
	}
	var page Page
	err = s.read(ctx, sp, func(r *repo) error {
		r.hide(ctx)
		page, err = r.list(ctx, at, prefix, after, limit)
		return err
	})
	if errors.Is(err, errNoRepo) && prefix == "" && at == "" {
		err = nil
	}
	if page.Docs == nil {
		page.Docs = []Entry{}
	}
	return page, err
}

func (s *Store) Read(ctx context.Context, sp access.Space, name, at string) (Doc, error) {
	doc, _, err := s.readDocument(ctx, sp, name, at, false, false)
	return doc, err
}

func (s *Store) Metadata(ctx context.Context, sp access.Space, name string) (Entry, error) {
	doc, _, err := s.readDocument(ctx, sp, name, "", false, true)
	return doc.Entry, err
}

func (s *Store) readDocument(ctx context.Context, sp access.Space, name, at string, identify, metadataOnly bool) (Doc, string, error) {
	if err := checkPath(name); err != nil {
		return Doc{}, "", err
	}
	var doc Doc
	var identity string
	err := s.read(ctx, sp, func(r *repo) error {
		r.hide(ctx)
		c, err := r.revision(ctx, at)
		if err != nil {
			return err
		}
		doc, err = r.readDoc(c, name, metadataOnly)
		if err == nil && identify && s.documentIdentity != nil {
			identity, err = s.documentIdentity(ctx, sp, name)
		}
		return err
	})
	return doc, identity, err
}

func (s *Store) ReadText(ctx context.Context, sp access.Space, name, at string, maxSize int64) (Doc, error) {
	if err := checkPath(name); err != nil {
		return Doc{}, err
	}
	var doc Doc
	err := s.read(ctx, sp, func(r *repo) error {
		r.hide(ctx)
		c, err := r.revision(ctx, at)
		if err != nil {
			return err
		}
		e, err := r.entryAt(c, name)
		if err != nil {
			return err
		}
		if e.Mode == filemode.Dir {
			return fmt.Errorf("%w: %s is a folder", ErrNotFound, name)
		}
		entry, p, err := r.describe(name, e.Hash)
		if err != nil {
			return err
		}
		switch {
		case p != nil:
			return fmt.Errorf("%w: %s is an unversioned file (a large file, audio, video or an archive): it can't be read as text", ErrInvalid, name)
		case !IsMarkdown(name) && entry.Size > maxSize:
			return fmt.Errorf("%w: %s is %d bytes: only text files up to %d KiB can be read", ErrInvalid, name, entry.Size, maxSize>>10)
		}
		content, err := r.blobBytes(e.Hash)
		if err != nil {
			return err
		}
		if bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content) {
			return fmt.Errorf("%w: %s isn't a text file: only Markdown documents and plain-text files can be read", ErrInvalid, name)
		}
		doc = Doc{Entry: entry, Content: content}
		return nil
	})
	return doc, err
}

func (s *Store) Put(ctx context.Context, sp access.Space, name string, content []byte, base string, by Author, message string) (Result, error) {
	if err := s.checkWrite(sp, name, content, by, message); err != nil {
		return Result{}, err
	}
	if err := checkVersion(base); err != nil {
		return Result{}, err
	}
	if err := checkWhiteboard(name, content); err != nil {
		return Result{}, err
	}
	if hidden := hiddenFrom(ctx); hidden != nil && hidden(name) {
		return Result{}, hiddenWrite(name, base)
	}
	found, err := s.scanUpload(ctx, sp, name, content)
	if err != nil {
		return Result{}, err
	}
	res, err := s.putStored(ctx, sp, name, content, base, by, message)
	return withFindings(res, err, found)
}

func (s *Store) putStored(ctx context.Context, sp access.Space, name string, content []byte, base string, by Author, message string) (Result, error) {
	if _, isPtr := parsePointer(content); s.unversioned(name, int64(len(content))) || (isPtr && !IsMarkdown(name)) {
		sg, err := s.stage(ctx, sp, name, bytes.NewReader(content), s.limits().MaxFileSize)
		if err != nil {
			return Result{}, err
		}
		defer sg.discard()
		return s.putUnversioned(ctx, sp, name, sg, base, by, message)
	}
	return s.put(ctx, sp, name, int64(len(content)), base, by, message, func(r *repo, _ *object.TreeEntry) (plumbing.Hash, error) {
		return r.storeBlob(content)
	})
}

func (s *Store) PutIf(ctx context.Context, sp access.Space, name string, content []byte, base string, by Author, message string, guard func() error) (Result, error) {
	if err := s.checkWrite(sp, name, content, by, message); err != nil {
		return Result{}, err
	}
	if err := checkVersion(base); err != nil {
		return Result{}, err
	}
	if !IsMarkdown(name) {
		return Result{}, fmt.Errorf("%w: a guarded change is for a Markdown document", ErrInvalid)
	}
	return s.putCore(ctx, sp, name, int64(len(content)), true, base, by, message, guard, nil, func(r *repo, _ *object.TreeEntry) (plumbing.Hash, error) {
		return r.storeBlob(content)
	})
}

func (s *Store) FindCommit(ctx context.Context, sp access.Space, message, agent string) (Commit, bool, error) {
	before := ""
	for {
		page, err := s.History(ctx, sp, "", before, MaxHistoryLimit)
		if err != nil {
			return Commit{}, false, err
		}
		for _, c := range page.Commits {
			if c.Message == message && c.Agent == agent {
				return c, true, nil
			}
		}
		if page.Next == "" {
			return Commit{}, false, nil
		}
		before = page.Next
		if err := ctx.Err(); err != nil {
			return Commit{}, false, err
		}
	}
}

func (s *Store) PutFile(ctx context.Context, sp access.Space, name string, src io.Reader, base string, by Author, message string) (Result, error) {
	return s.putFileGuarded(ctx, sp, name, src, base, by, message, nil)
}

func (s *Store) putFileGuarded(ctx context.Context, sp access.Space, name string, src io.Reader, base string, by Author, message string, barrier func() (func(), error)) (Result, error) {
	if err := s.checkWrite(sp, name, nil, by, message); err != nil {
		return Result{}, err
	}
	if err := checkVersion(base); err != nil {
		return Result{}, err
	}
	lim := s.limits()
	if IsMarkdown(name) || shapes.IsPath(name) {
		limit := lim.LargeFileSize
		if shapes.IsPath(name) {
			limit = scene.MaxFileBytes
		}
		content, err := io.ReadAll(io.LimitReader(src, limit+1))
		if err != nil {
			return Result{}, err
		}
		if IsMarkdown(name) && int64(len(content)) > limit {
			return Result{}, errTooLarge(name, limit)
		}
		if barrier == nil {
			return s.Put(ctx, sp, name, content, base, by, message)
		}
		if err := s.checkWrite(sp, name, content, by, message); err != nil {
			return Result{}, err
		}
		if err := checkWhiteboard(name, content); err != nil {
			return Result{}, err
		}
		found, err := s.scanUpload(ctx, sp, name, content)
		if err != nil {
			return Result{}, err
		}
		res, err := s.putCore(ctx, sp, name, int64(len(content)), true, base, by, message, nil, barrier, func(r *repo, _ *object.TreeEntry) (plumbing.Hash, error) {
			return r.storeBlob(content)
		})
		return withFindings(res, err, found)
	}
	sg, err := s.stage(ctx, sp, name, src, lim.MaxFileSize)
	if err != nil {
		return Result{}, err
	}
	defer sg.discard()
	if !s.unversioned(name, sg.ptr.size) {
		content, err := sg.bytes()
		if err != nil {
			return Result{}, s.refusedIfRemoved(ctx, sp, err)
		}
		if _, isPtr := parsePointer(content); !isPtr {
			found, err := s.scanUpload(ctx, sp, name, content)
			if err != nil {
				return Result{}, err
			}
			res, err := s.putCore(ctx, sp, name, int64(len(content)), true, base, by, message, nil, barrier, func(r *repo, _ *object.TreeEntry) (plumbing.Hash, error) {
				return r.storeBlob(content)
			})
			return withFindings(res, err, found)
		}
	}
	return s.putUnversionedIf(ctx, sp, name, sg, base, by, message, barrier)
}

func (s *Store) putUnversioned(ctx context.Context, sp access.Space, name string, sg *staged, base string, by Author, message string) (Result, error) {
	return s.putUnversionedIf(ctx, sp, name, sg, base, by, message, nil)
}

func (s *Store) putUnversionedIf(ctx context.Context, sp access.Space, name string, sg *staged, base string, by Author, message string, barrier func() (func(), error)) (Result, error) {
	return s.putCore(ctx, sp, name, maxPointerSize, false, base, by, message, nil, barrier, s.unversionedStore(sp, name, sg))
}

func (s *Store) unversionedStore(sp access.Space, name string, sg *staged) func(r *repo, cur *object.TreeEntry) (plumbing.Hash, error) {
	return func(r *repo, cur *object.TreeEntry) (plumbing.Hash, error) {
		if err := r.refuseUnversioning(name, cur); err != nil {
			return plumbing.ZeroHash, err
		}
		r.collect = true
		if !r.hasObject(sg.ptr.oid) {
			used, err := r.unversionedSize()
			if err != nil {
				return plumbing.ZeroHash, err
			}
			var freed int64
			if cur != nil {
				if _, p, err := r.describe(name, cur.Hash); err != nil {
					return plumbing.ZeroHash, err
				} else if p != nil && r.hasObject(p.oid) {
					freed = p.size
					used -= p.size
				}
			}
			if used+sg.ptr.size > s.limits().MaxUnversionedSize {
				return plumbing.ZeroHash, fmt.Errorf("%w: its unversioned files would be over %d bytes", ErrRepoFull, s.limits().MaxUnversionedSize)
			}
			if err := s.reserveQuota(r, sp, sg.ptr.size-freed+changeOverhead); err != nil {
				return plumbing.ZeroHash, err
			}
			if err := r.adopt(sg); err != nil {
				return plumbing.ZeroHash, err
			}
		} else if err := s.reserveQuota(r, sp, changeOverhead); err != nil {
			return plumbing.ZeroHash, err
		}
		return r.storeBlob(sg.ptr.encode())
	}
}

func (s *Store) put(ctx context.Context, sp access.Space, name string, adding int64, base string, by Author, message string, store func(r *repo, cur *object.TreeEntry) (plumbing.Hash, error)) (Result, error) {
	return s.putCore(ctx, sp, name, adding, true, base, by, message, nil, nil, store)
}

func (s *Store) putCore(ctx context.Context, sp access.Space, name string, adding int64, quotaFirst bool, base string, by Author, message string, guard func() error, barrier func() (func(), error), store func(r *repo, cur *object.TreeEntry) (plumbing.Hash, error)) (Result, error) {
	var res Result
	err := s.writeQ(ctx, sp, adding, quotaFirst, true, func(r *repo) error {
		if guard != nil {
			if err := guard(); err != nil {
				return err
			}
		}
		head, err := r.head()
		if err != nil {
			return err
		}
		cur, err := r.entryAt(head, name)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		verb := "Create"
		switch {
		case cur != nil && cur.Mode == filemode.Dir:
			return errorf(apierr.CodeDocPathTaken, pathParams(name), "%w: %s is a folder", ErrConflict, name)
		case cur == nil && base != "":
			return errorf(apierr.CodeDocDeleted, pathParams(name), "%w: %s was deleted since version %s", ErrConflict, name, base)
		case cur != nil && base == "":
			return errorf(apierr.CodeDocExists, pathParams(name), "%w: %s already exists; send the version you edited as base_version", ErrConflict, name)
		case cur != nil && cur.Hash.String() != base:
			return errorf(apierr.CodeDocChanged, pathParams(name), "%w: %s has changed since version %s", ErrConflict, name, base)
		case cur != nil:
			verb = "Update"
			r.collect = r.collect || !IsMarkdown(name)
		}
		blob, err := store(r, cur)
		if err != nil {
			return err
		}
		rewrite := false
		if cur != nil && cur.Mode != filemode.Dir {
			if rewrite, err = r.becomesUnversioned(name, cur.Hash, blob); err != nil {
				return err
			}
		}
		if rewrite {
			if err := r.refuseIfHeld(name); err != nil {
				return err
			}
			if err := r.planRewrite(rewritePlan{after: head.Hash.String(), paths: []string{name}}); err != nil {
				return err
			}
		}
		if barrier != nil {
			release, err := barrier()
			if err != nil {
				return err
			}
			if release != nil {
				defer release()
			}
		}
		commit, err := r.change(head, []edit{{name: name, hash: blob}}, by, orDefault(message, verb+" "+name))
		if rewrite {
			commit = r.afterChange(sp, commit, err)
		}
		if err != nil {
			return err
		}
		res, err = r.result(commit, name, blob)
		return err
	})
	return res, err
}

func (s *Store) Open(ctx context.Context, sp access.Space, name, at string) (Entry, File, error) {
	return s.open(ctx, sp, name, at, "")
}

func (s *Store) open(ctx context.Context, sp access.Space, name, at, version string) (Entry, File, error) {
	if err := checkPath(name); err != nil {
		return Entry{}, nil, err
	}
	var entry Entry
	var file File
	err := s.read(ctx, sp, func(r *repo) error {
		r.hide(ctx)
		c, err := r.revision(ctx, at)
		if err != nil {
			return err
		}
		e, err := r.entryAt(c, name)
		if err != nil {
			return err
		}
		if e.Mode == filemode.Dir {
			return fmt.Errorf("%w: %s is a folder", ErrNotFound, name)
		}
		if err := checkBase(e, name, version); err != nil {
			return err
		}
		var p *pointer
		if entry, p, err = r.describe(name, e.Hash); err != nil {
			return err
		}
		if p != nil {
			f, err := r.openObject(p, name)
			file = f
			return err
		}
		content, err := r.blobBytes(e.Hash)
		file = bytesFile{bytes.NewReader(content)}
		return err
	})
	if err != nil {
		return Entry{}, nil, err
	}
	return entry, file, nil
}

type File interface {
	io.ReadSeeker
	io.Closer
}

type bytesFile struct{ *bytes.Reader }

func (bytesFile) Close() error { return nil }

func (s *Store) Move(ctx context.Context, sp access.Space, from, to, base string, by Author, message string) (Result, error) {
	return s.move(ctx, sp, from, to, base, by, message, false)
}

func (s *Store) MoveKept(ctx context.Context, sp access.Space, from, to, base string, by Author, message string) (Result, error) {
	return s.move(ctx, sp, from, to, base, by, message, true)
}

func (s *Store) move(ctx context.Context, sp access.Space, from, to, base string, by Author, message string, kept bool) (Result, error) {
	if err := s.checkWrite(sp, from, nil, by, message); err != nil {
		return Result{}, err
	}
	if err := checkPath(to); err != nil {
		return Result{}, err
	}
	if err := checkVersion(base); err != nil {
		return Result{}, err
	}
	if from == to || strings.HasPrefix(to, from+"/") {
		return Result{}, errorf(apierr.CodeDocMoveIntoItself, pathParams(from), "%w: can't move %s into itself", ErrInvalid, from)
	}
	base = s.settle(sp, from, base)
	var res Result
	err := s.write(ctx, sp, 0, false, func(r *repo) error {
		r.hide(ctx)
		head, err := r.head()
		if err != nil {
			return err
		}
		cur, err := r.entryAt(head, from)
		if err != nil {
			return err
		}
		if err := checkBase(cur, from, base); err != nil {
			return err
		}
		if cur.Mode != filemode.Dir && IsMarkdown(from) != IsMarkdown(to) {
			other := from
			if IsMarkdown(from) {
				other = to
			}
			if _, p, err := r.describe(other, cur.Hash); err != nil {
				return err
			} else if p != nil {
				return errorf(apierr.CodeDocMoveKind, pathParams(from), "%w: %s is unversioned and can't become a Markdown document, or the other way round", ErrInvalid, from)
			}
		}
		if r.isHidden(to) {
			return fmt.Errorf("%w: %s", ErrNotFound, to)
		}
		if _, err := r.entryAt(head, to); err == nil {
			return errorf(apierr.CodeDocExists, pathParams(to), "%w: %s already exists", ErrConflict, to)
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		edits, err := r.moveEdits(sp, cur, from, to)
		if err != nil {
			return err
		}
		moved, rewrite := cur.Hash, false
		if cur.Mode != filemode.Dir {
			entry, p, err := r.describe(from, cur.Hash)
			if err != nil {
				return err
			}
			if p == nil && s.unversioned(to, entry.Size) {
				if err := r.refuseIfHeld(from); err != nil {
					return err
				}
				if kept {
					return fmt.Errorf("%w: moving %s to %s would make it an unversioned file, kept outside git, and take its older versions out of history for good; keep a name of the same kind (the same kind of extension), or ask the person to rename it in the web app",
						ErrInvalid, from, to)
				}
				r.collect = true
				ptr, err := r.toLFS(cur.Hash, s.limits().MaxUnversionedSize)
				if err != nil {
					return err
				}
				if moved, err = r.storeBlob(ptr.encode()); err != nil {
					return err
				}
				edits = []edit{{name: from}, {name: to, hash: moved}}
				rewrite = true
				if err := r.planRewrite(rewritePlan{after: head.Hash.String(), paths: []string{from}}); err != nil {
					return err
				}
			}
		}
		for _, e := range edits {
			if e.hash.IsZero() {
				if err := s.removed(sp, e.name); err != nil {
					return err
				}
			}
		}
		intoPrivate, err := s.markCopy(sp, from, to)
		if err != nil {
			return err
		}
		commit, err := r.change(head, edits, by, orDefault(message, "Move "+from+" to "+to))
		if err == nil {
			var keep *Mark
			if intoPrivate {
				keep = &Mark{Folder: cur.Mode == filemode.Dir}
			}
			s.markDrop(sp, from, keep)
		}
		if rewrite {
			commit = r.afterChange(sp, commit, err)
		}
		if err != nil || cur.Mode == filemode.Dir {
			res = Result{Commit: commit}
			return err
		}
		res, err = r.result(commit, to, moved)
		return err
	})
	return res, err
}

func (s *Store) Delete(ctx context.Context, sp access.Space, name, base string, by Author, message string) (Result, error) {
	return s.delete(ctx, sp, name, base, by, message, false)
}

func (s *Store) DeleteKept(ctx context.Context, sp access.Space, name, base string, by Author, message string) (Result, error) {
	return s.delete(ctx, sp, name, base, by, message, true)
}

func (s *Store) delete(ctx context.Context, sp access.Space, name, base string, by Author, message string, kept bool) (Result, error) {
	if err := s.checkWrite(sp, name, nil, by, message); err != nil {
		return Result{}, err
	}
	if err := checkVersion(base); err != nil {
		return Result{}, err
	}
	var res Result
	err := s.write(ctx, sp, -1, false, func(r *repo) error {
		r.hide(ctx)
		head, err := r.head()
		if err != nil {
			return err
		}
		cur, err := r.entryAt(head, name)
		if err != nil {
			return err
		}
		if cur.Mode == filemode.Dir {
			return errorf(apierr.CodeDocDeleteFolder, pathParams(name), "%w: %s is a folder; delete its documents", ErrInvalid, name)
		}
		if err := checkBase(cur, name, base); err != nil {
			return err
		}
		if err := r.refuseUnversionedRemoval(name, cur.Hash); err != nil {
			return err
		}
		if kept {
			if _, p, err := r.describe(name, cur.Hash); err != nil {
				return err
			} else if p != nil {
				return fmt.Errorf("%w: %s is an unversioned file (a large file, audio, video or an archive): deleting it removes its bytes for good and no tool can bring them back; ask the person to delete it in the web app", ErrInvalid, name)
			}
		}
		r.collect = !IsMarkdown(name)
		if err := s.removed(sp, name); err != nil {
			return err
		}
		commit, err := r.change(head, []edit{{name: name}}, by, orDefault(message, "Delete "+name))
		if err == nil {
			s.markDrop(sp, name, nil)
		}
		res = Result{Commit: commit}
		return err
	})
	return res, err
}

func (s *Store) History(ctx context.Context, sp access.Space, name, before string, limit int) (History, error) {
	if name != "" {
		if err := checkPath(name); err != nil {
			return History{}, err
		}
	}
	limit, err := pageLimit(limit, DefaultHistoryLimit, MaxHistoryLimit)
	if err != nil {
		return History{}, err
	}
	var h History
	err = s.read(ctx, sp, func(r *repo) error {
		r.hide(ctx)
		h, err = r.history(ctx, name, before, limit)
		return err
	})
	if errors.Is(err, errNoRepo) && before == "" {
		err = nil
	}
	if h.Commits == nil {
		h.Commits = []Commit{}
	}
	return h, err
}

func (s *Store) Restore(ctx context.Context, sp access.Space, name, at, base string, by Author, message string) (Result, error) {
	return s.restore(ctx, sp, name, at, base, "", by, message, false, false)
}

func (s *Store) RestoreKept(ctx context.Context, sp access.Space, name, at, base string, by Author, message string) (Result, error) {
	return s.restore(ctx, sp, name, at, base, "", by, message, true, false)
}

func (s *Store) RestoreAbsent(ctx context.Context, sp access.Space, name, at string, by Author, message string) (Result, error) {
	return s.restore(ctx, sp, name, at, "", "", by, message, false, true)
}

func (s *Store) RestoreDeleted(ctx context.Context, sp access.Space, name, at, deletion string, by Author, message string) (Result, error) {
	if deletion == "" {
		return Result{}, fmt.Errorf("%w: the deletion commit is required", ErrInvalid)
	}
	return s.restore(ctx, sp, name, at, "", deletion, by, message, false, true)
}

func (s *Store) restore(ctx context.Context, sp access.Space, name, at, base, deletion string, by Author, message string, kept, absent bool) (Result, error) {
	if err := s.checkWrite(sp, name, nil, by, message); err != nil {
		return Result{}, err
	}
	if err := checkVersion(base); err != nil {
		return Result{}, err
	}
	if at == "" {
		return Result{}, fmt.Errorf("%w: the commit to restore is required", ErrInvalid)
	}
	var res Result
	err := s.write(ctx, sp, 0, false, func(r *repo) error {
		r.hide(ctx)
		c, err := r.revision(ctx, at)
		if err != nil {
			return err
		}
		old, err := r.entryAt(c, name)
		if err != nil {
			return err
		}
		if old.Mode == filemode.Dir {
			return fmt.Errorf("%w: %s was a folder at %s", ErrInvalid, name, at)
		}
		oldEntry, oldPtr, err := r.describe(name, old.Hash)
		if err != nil {
			return err
		}
		if oldPtr != nil && !r.hasObject(oldPtr.oid) {
			return fmt.Errorf("%w: %s at %s", ErrNotKept, name, at)
		}
		if kept && oldPtr != nil && !s.unversioned(name, oldEntry.Size) {
			return fmt.Errorf("%w: %s at %s was an unversioned file, and under this name it would be a versioned one; restoring it would make a document of a pointer", ErrInvalid, name, at)
		}
		r.collect = !IsMarkdown(name)
		head, err := r.head()
		if err != nil {
			return err
		}
		cur, err := r.entryAt(head, name)
		if errors.Is(err, ErrNotFound) {
			if base != "" {
				return errorf(apierr.CodeDocDeleted, pathParams(name), "%w: %s was deleted since version %s", ErrConflict, name, base)
			}
			if deletion != "" {
				last, err := r.lastChange(head, name)
				if err != nil {
					return err
				}
				if last == nil || last.Hash.String() != deletion {
					return errorf(apierr.CodeDocChanged, pathParams(name), "%w: %s changed since the deletion at %s", ErrConflict, name, deletion)
				}
			}
		} else if err != nil {
			return err
		} else if absent {
			return errorf(apierr.CodeDocPathTaken, pathParams(name), "%w: %s is already in use", ErrConflict, name)
		} else if err := checkBase(cur, name, base); err != nil {
			return err
		} else if kept && cur.Hash != old.Hash {
			if _, curPtr, err := r.describe(name, cur.Hash); err != nil {
				return err
			} else if curPtr != nil && (oldPtr == nil || oldPtr.oid != curPtr.oid) {
				return fmt.Errorf("%w: %s is an unversioned file and restoring %s would replace it with different content, removing its current bytes for good; ask the person to restore it in the web app", ErrInvalid, name, at[:7])
			}
		}
		commit, err := r.change(head, []edit{{name: name, hash: old.Hash}}, by,
			orDefault(message, "Restore "+name+" from "+at[:7]))
		if err != nil {
			return err
		}
		res, err = r.result(commit, name, old.Hash)
		return err
	})
	return res, err
}

func (s *Store) read(ctx context.Context, sp access.Space, fn func(*repo) error) error {
	if !sp.Access.Allows(access.Read) {
		return access.ErrNotFound
	}
	st := s.lockSpace(sp, false, false)
	defer st.mu.RUnlock()
	if err := s.admit(ctx, st, sp); err != nil {
		return err
	}
	r, err := openRepo(s.dataDir, sp, st, false)
	if err != nil {
		return err
	}
	if r == nil {
		return errNoRepo
	}
	defer r.close()
	return fn(r)
}

const changeOverhead = 1 << 10

func (s *Store) write(ctx context.Context, sp access.Space, adding int64, create bool, fn func(*repo) error) error {
	return s.writeQ(ctx, sp, adding, true, create, fn)
}

func (s *Store) writeQ(ctx context.Context, sp access.Space, adding int64, quotaFirst, create bool, fn func(*repo) error) error {
	err := s.writeLocked(ctx, sp, adding, quotaFirst, create, fn)
	s.changed(sp)
	return err
}

func (s *Store) writeLocked(ctx context.Context, sp access.Space, adding int64, quotaFirst, create bool, fn func(*repo) error) error {
	st := s.lockSpace(sp, true, true)
	defer st.mu.Unlock()
	if err := s.admit(ctx, st, sp); err != nil {
		return err
	}
	r, err := openRepo(s.dataDir, sp, st, create)
	if err != nil {
		return err
	}
	if r == nil {
		return errNoRepo
	}
	defer r.close()
	r.hold = s.holdCheck(sp)
	r.whiteboards = s.whiteboards
	r.space = sp
	if err := r.repair(); err != nil {
		return err
	}
	if _, err := r.resumeRewrite(sp); err != nil {
		slog.Warn("knowledge: taking a file's old versions out of history; it is retried at the next change", "space", sp.ID, "err", err)
	}
	defer func() {
		s.publishUsage(r)
		for _, release := range r.releases {
			release()
		}
	}()
	size, err := r.size()
	if err != nil {
		return err
	}
	if adding >= 0 && size+adding+changeOverhead > s.limits().MaxRepoSize {
		return fmt.Errorf("%w (limit %d bytes)", ErrRepoFull, s.limits().MaxRepoSize)
	}
	if adding > 0 && quotaFirst {
		if err := s.reserveQuota(r, sp, adding+changeOverhead); err != nil {
			return err
		}
	}
	err = fn(r)
	for _, hook := range s.onCommit {
		hook(sp, r.touched)
	}
	if r.collect && !r.keepsUnversionedBytes() {
		if gcErr := r.gc(); gcErr != nil {
			slog.Warn("knowledge: removing unversioned files' old bytes", "space", sp.ID, "err", gcErr)
		}
	}
	return err
}

func errTooLarge(name string, limit int64) error {
	return errorf(apierr.CodeFileTooLarge, apierr.Params{"path": name, "max": limit}, "%w: %s is over %d bytes", ErrTooLarge, name, limit)
}

func checkAccess(sp access.Space) error {
	switch {
	case !sp.Access.Allows(access.Read):
		return access.ErrNotFound
	case !sp.Access.Allows(access.Write):
		return ErrReadOnly
	}
	return nil
}

func checkAuthor(by Author, message string) error {
	if strings.TrimSpace(by.Name) == "" || strings.TrimSpace(by.Email) == "" {
		return fmt.Errorf("%w: a change needs its author's name and email", ErrInvalid)
	}
	return checkMessage(message)
}

func (s *Store) checkWrite(sp access.Space, name string, content []byte, by Author, message string) error {
	if err := checkAccess(sp); err != nil {
		return err
	}
	if err := checkPath(name); err != nil {
		return err
	}
	limit := s.limits().MaxFileSize
	if IsMarkdown(name) {
		limit = s.limits().LargeFileSize
	}
	if int64(len(content)) > limit {
		return errTooLarge(name, limit)
	}
	if IsMarkdown(name) && !utf8.Valid(content) {
		return errorf(apierr.CodeDocNotUTF8, pathParams(name), "%w: %s isn't UTF-8 text", ErrInvalid, name)
	}
	if _, isPtr := parsePointer(content); isPtr && IsMarkdown(name) {
		return fmt.Errorf("%w: a Markdown document can't be exactly a Git LFS pointer", ErrInvalid)
	}
	return checkAuthor(by, message)
}

func checkWhiteboard(name string, content []byte) error {
	if !shapes.IsPath(name) {
		return nil
	}
	_, err := scene.Parse(content)
	return err
}

func IsMarkdown(name string) bool { return strings.EqualFold(path.Ext(name), ".md") }

func checkPath(name string) error {
	if err := access.CheckName(name); err != nil {
		return errorf(apierr.CodeDocNameInvalid, apierr.Params{"name": name}, "%w: %w", ErrInvalid, err)
	}
	if len(name) > MaxPathLen {
		return errorf(apierr.CodeDocPathTooLong, apierr.Params{"max": MaxPathLen}, "%w: a path is at most %d bytes", ErrInvalid, MaxPathLen)
	}
	elems := strings.Split(name, "/")
	if len(elems) > MaxDepth {
		return errorf(apierr.CodeDocPathTooDeep, apierr.Params{"max": MaxDepth}, "%w: a path has at most %d levels", ErrInvalid, MaxDepth)
	}
	for _, e := range elems {
		if len(e) > MaxNameLen {
			return errorf(apierr.CodeDocNameTooLong, apierr.Params{"max": MaxNameLen}, "%w: a file or folder name is at most %d bytes", ErrInvalid, MaxNameLen)
		}
	}
	return nil
}

func checkVersion(v string) error {
	if v != "" && !isHash(v) {
		return fmt.Errorf("%w: %q isn't a version", ErrInvalid, v)
	}
	return nil
}

func isHash(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func checkMessage(m string) error {
	if utf8.RuneCountInString(m) > MaxMessageLen {
		return errorf(apierr.CodeDocMessageInvalid, apierr.Params{"max": MaxMessageLen}, "%w: a message is at most %d characters", ErrInvalid, MaxMessageLen)
	}
	for _, r := range m {
		if unicode.IsControl(r) {
			return errorf(apierr.CodeDocMessageInvalid, apierr.Params{"max": MaxMessageLen}, "%w: a message is one line of text", ErrInvalid)
		}
	}
	return nil
}

func checkBase(cur *object.TreeEntry, name, base string) error {
	switch {
	case base == "":
		return nil
	case cur.Mode == filemode.Dir:
		return fmt.Errorf("%w: %s is a folder; base_version is for documents", ErrInvalid, name)
	case cur.Hash.String() != base:
		return errorf(apierr.CodeDocChanged, pathParams(name), "%w: %s has changed since version %s", ErrConflict, name, base)
	}
	return nil
}

func orDefault(message, def string) string {
	if m := strings.TrimSpace(message); m != "" {
		return m
	}
	return def
}

func pageLimit(n, def, maxN int) (int, error) {
	switch {
	case n == 0:
		return def, nil
	case n < 0 || n > maxN:
		return 0, fmt.Errorf("%w: limit must be 1 to %d", ErrInvalid, maxN)
	}
	return n, nil
}

const timeFormat = "2006-01-02T15:04:05.000Z"

var now = time.Now
