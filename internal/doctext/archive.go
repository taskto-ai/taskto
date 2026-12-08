package doctext

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

var errBudget = errors.New("doctext: a read limit was reached")

const (
	eocdSignature     = "PK\x05\x06"
	eocdMinSize       = 22
	maxZipComment     = 1<<16 - 1
	maxXMLDepth       = 256
	maxDirectoryEntry = 512
)

type budget struct {
	ctx  context.Context
	left int64
}

type limitedReader struct {
	r    io.Reader
	b    *budget
	part int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if err := l.b.ctx.Err(); err != nil {
		return 0, err
	}
	allowed := min(l.part, l.b.left)
	if allowed < 0 {
		allowed = 0
	}
	if int64(len(p)) > allowed+1 {
		p = p[:allowed+1]
	}
	n, err := l.r.Read(p)
	if int64(n) > allowed {
		l.b.left = 0
		l.part = 0
		return int(allowed), errBudget
	}
	l.part -= int64(n)
	l.b.left -= int64(n)
	return n, err
}

type archive struct {
	files   map[string]*zip.File
	b       *budget
	lim     Limits
	clipped bool
}

func openArchive(ctx context.Context, r io.ReaderAt, size int64, lim Limits) (*archive, error) {
	if size < eocdMinSize {
		return nil, fmt.Errorf("%w: it is not a zip file (an encrypted or older-format file can't be read)", ErrCorrupt)
	}
	r = ctxReaderAt{ctx: ctx, r: r}
	if err := checkDirectory(r, size, lim.MaxEntries); err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(r, size)
	if cerr := ctx.Err(); cerr != nil {
		return nil, cerr
	}
	if err != nil {
		return nil, fmt.Errorf("%w: it is not an Office Open XML file (an encrypted or older-format file can't be read)", ErrCorrupt)
	}
	if len(zr.File) > lim.MaxEntries {
		return nil, fmt.Errorf("%w: it holds more than %d entries", ErrTooLarge, lim.MaxEntries)
	}
	a := &archive{files: make(map[string]*zip.File, len(zr.File)), b: &budget{ctx: ctx, left: lim.MaxTotalBytes}, lim: lim}
	for _, f := range zr.File {
		if _, dup := a.files[f.Name]; !dup {
			a.files[f.Name] = f
		}
	}
	return a, nil
}

type ctxReaderAt struct {
	ctx context.Context
	r   io.ReaderAt
}

func (c ctxReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.ReadAt(p, off)
}

func checkDirectory(r io.ReaderAt, size int64, max int) error {
	tail := min(size, eocdMinSize+maxZipComment)
	buf := make([]byte, tail)
	if _, err := r.ReadAt(buf, size-tail); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	i := strings.LastIndex(string(buf), eocdSignature)
	if i < 0 || len(buf)-i < eocdMinSize {
		return fmt.Errorf("%w: it is not a zip file (an encrypted or older-format file can't be read)", ErrCorrupt)
	}
	entries := int(binary.LittleEndian.Uint16(buf[i+10:]))
	if entries == 0xFFFF || entries > max {
		return fmt.Errorf("%w: it holds more than %d entries", ErrTooLarge, max)
	}
	directorySize := int64(binary.LittleEndian.Uint32(buf[i+12:]))
	directoryOffset := int64(binary.LittleEndian.Uint32(buf[i+16:]))
	if directorySize > int64(max)*maxDirectoryEntry {
		return fmt.Errorf("%w: its list of entries is too large", ErrTooLarge)
	}
	if directoryOffset+directorySize != size-tail+int64(i) {
		return fmt.Errorf("%w: its list of entries is not where it says", ErrCorrupt)
	}
	return nil
}

type readCloser struct {
	io.Reader
	c io.Closer
}

func (r readCloser) Close() error { return r.c.Close() }

func (a *archive) open(name string) (io.ReadCloser, error) {
	f, ok := a.files[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s is missing", ErrCorrupt, name)
	}
	rc, err := f.Open()
	if cerr := a.b.ctx.Err(); cerr != nil {
		return nil, cerr
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s can't be opened", ErrCorrupt, name)
	}
	return readCloser{Reader: &limitedReader{r: rc, b: a.b, part: a.lim.MaxPartBytes}, c: rc}, nil
}

type walker struct {
	d     *xml.Decoder
	depth int
	a     *archive
}

func (a *archive) walk(name string, handle func(w *walker, t xml.Token) (bool, error)) error {
	rc, err := a.open(name)
	if err != nil {
		return err
	}
	defer rc.Close()
	d := xml.NewDecoder(rc)
	d.Strict = false
	w := &walker{d: d, a: a}
	for {
		t, err := w.next()
		if err != nil {
			return a.walkEnd(name, err)
		}
		more, err := handle(w, t)
		if err != nil {
			return a.walkEnd(name, err)
		}
		if !more {
			return nil
		}
	}
}

func (a *archive) walkEnd(name string, err error) error {
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case errors.Is(err, errBudget):
		return errBudget
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, ErrCorrupt):
		return err
	}
	return fmt.Errorf("%w: %s can't be read", ErrCorrupt, name)
}

func (w *walker) next() (xml.Token, error) {
	t, err := w.d.Token()
	if err != nil {
		return nil, err
	}
	switch t.(type) {
	case xml.StartElement:
		w.depth++
		if w.depth > maxXMLDepth {
			return nil, fmt.Errorf("%w: its elements are nested too deeply", ErrCorrupt)
		}
	case xml.EndElement:
		w.depth--
	}
	return t, nil
}

func (w *walker) skip() error {
	target := w.depth - 1
	for w.depth > target {
		if _, err := w.next(); err != nil {
			return err
		}
	}
	return nil
}

func (w *walker) text(limit int) (string, error) {
	target := w.depth - 1
	var b strings.Builder
	for w.depth > target {
		t, err := w.next()
		if err != nil {
			return "", err
		}
		if c, ok := t.(xml.CharData); ok && len(c) > 0 {
			room := limit - b.Len()
			if len(c) > room {
				w.a.clipped = true
			}
			if room > 0 {
				b.Write(clampRunes(c, room))
			}
		}
	}
	return b.String(), nil
}

func clampRunes(c []byte, room int) []byte {
	if len(c) <= room {
		return c
	}
	for room > 0 && !utf8.RuneStart(c[room]) {
		room--
	}
	return c[:room]
}
