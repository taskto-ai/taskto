package doctext

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	ErrUnsupported = errors.New("doctext: not a document format that can be read")
	ErrTooLarge    = errors.New("doctext: the file is too large to read")
	ErrCorrupt     = errors.New("doctext: the file is damaged or not what its name says")
)

const (
	FormatDOCX = "docx"
	FormatXLSX = "xlsx"
	FormatPPTX = "pptx"
	FormatPDF  = "pdf"
)

type Limits struct {
	MaxInput        int64
	MaxEntries      int
	MaxPartBytes    int64
	MaxTotalBytes   int64
	MaxOutput       int
	MaxRows         int
	MaxColumns      int
	MaxSharedString int
}

func DefaultLimits() Limits {
	return Limits{
		MaxInput:        256 << 20,
		MaxEntries:      4096,
		MaxPartBytes:    32 << 20,
		MaxTotalBytes:   64 << 20,
		MaxOutput:       1 << 20,
		MaxRows:         10000,
		MaxColumns:      256,
		MaxSharedString: 200000,
	}
}

type Result struct {
	Format    string
	Text      string
	Truncated bool
	Reached   string
}

func Format(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".docx":
		return FormatDOCX
	case ".xlsx":
		return FormatXLSX
	case ".pptx":
		return FormatPPTX
	case ".pdf":
		return FormatPDF
	}
	return ""
}

func Supported(name string) bool { return Format(name) != "" }

func Extract(ctx context.Context, name string, r io.ReaderAt, size int64, lim Limits) (Result, error) {
	format := Format(name)
	if format == "" {
		return Result{}, ErrUnsupported
	}
	if size > lim.MaxInput {
		return Result{}, fmt.Errorf("%w: %d bytes, and at most %d are read", ErrTooLarge, size, lim.MaxInput)
	}
	s := &sink{max: lim.MaxOutput}
	var a *archive
	var err error
	if format == FormatPDF {
		err = readPDF(ctx, r, size, s, lim)
	} else if a, err = openArchive(ctx, r, size, lim); err == nil {
		switch format {
		case FormatDOCX:
			err = readDocx(a, s)
		case FormatXLSX:
			err = readXlsx(a, s, lim)
		default:
			err = readPptx(a, s)
		}
	}
	if err != nil {
		return Result{}, err
	}
	if a != nil && a.clipped {
		s.note(fmt.Sprintf("a piece of text over %d bytes was cut", maxCellText))
	}
	res := Result{Format: format, Text: s.b.String(), Truncated: s.truncated, Reached: s.reached}
	if s.truncated {
		res.Text += s.marker()
	}
	return res, nil
}

type sink struct {
	b         strings.Builder
	max       int
	full      bool
	truncated bool
	reached   string
	notes     []string
	moreNotes int
}

func (s *sink) add(text string) bool {
	if s.full {
		return false
	}
	room := s.max - s.b.Len()
	if len(text) <= room {
		s.b.WriteString(text)
		return true
	}
	n := room
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	s.b.WriteString(text[:n])
	s.full = true
	s.truncated = true
	s.notes = append(s.notes, fmt.Sprintf("the output limit of %d bytes", s.max))
	return false
}

func (s *sink) note(text string) {
	s.truncated = true
	if slices.Contains(s.notes, text) {
		return
	}
	if len(s.notes) >= maxNotes {
		s.moreNotes++
		return
	}
	s.notes = append(s.notes, text)
}

func (s *sink) marker() string {
	where := ""
	if s.reached != "" {
		where = " Reached " + s.reached + "."
	}
	notes := strings.Join(s.notes, "; ")
	if s.moreNotes > 0 {
		notes += fmt.Sprintf("; and %d more limits", s.moreNotes)
	}
	return "\n\n[Truncated: " + notes + "." + where + "]\n"
}

const (
	maxNotes     = 8
	maxNameBytes = 120
)

func clampName(name string) string {
	name = cleanCell(name)
	if len(name) <= maxNameBytes {
		return name
	}
	n := maxNameBytes
	for n > 0 && !utf8.RuneStart(name[n]) {
		n--
	}
	return name[:n] + "…"
}

func cleanCell(text string) string {
	if !strings.ContainsAny(text, "\t\r\n") {
		return text
	}
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\r' || r == '\n' {
			return ' '
		}
		return r
	}, text)
}
