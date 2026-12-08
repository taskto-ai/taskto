package doctext

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type part struct {
	name string
	body io.Reader
}

func str(name, body string) part { return part{name, strings.NewReader(body)} }

func build(t testing.TB, parts ...part) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := zw.Create(p.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(w, p.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func extract(t testing.TB, name string, data []byte, lim Limits) (Result, error) {
	t.Helper()
	return Extract(context.Background(), name, bytes.NewReader(data), int64(len(data)), lim)
}

func mustExtract(t testing.TB, name string, data []byte) Result {
	t.Helper()
	res, err := extract(t, name, data, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

const wNS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"`

func docxFile(t testing.TB, body string) []byte {
	return build(t, str("word/document.xml", `<?xml version="1.0"?><w:document `+wNS+`><w:body>`+body+`</w:body></w:document>`))
}

func TestDocxParagraphsAndTablesInOrder(t *testing.T) {
	body := `<w:p><w:r><w:t>Title</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>one</w:t><w:tab/><w:t>two</w:t><w:br/><w:t>three</w:t></w:r></w:p>` +
		`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>A1</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>B1</w:t></w:r></w:p><w:p><w:r><w:t>B1b</w:t></w:r></w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:p><w:r><w:t>A2</w:t></w:r></w:p></w:tc><w:tc><w:p/></w:tc></w:tr></w:tbl>` +
		`<w:p><w:del><w:r><w:delText>gone</w:delText></w:r></w:del><w:ins><w:r><w:t>added</w:t></w:r></w:ins></w:p>` +
		`<mc:AlternateContent><mc:Choice><w:p><w:r><w:t>box</w:t></w:r></w:p></mc:Choice><mc:Fallback><w:p><w:r><w:t>box</w:t></w:r></w:p></mc:Fallback></mc:AlternateContent>` +
		`<w:p><w:r><w:t>Last</w:t></w:r></w:p>`
	res := mustExtract(t, "report.docx", docxFile(t, body))
	want := "Title\none\ttwo\nthree\nA1\tB1 B1b\nA2\t\nadded\nbox\nLast\n"
	if res.Text != want || res.Truncated || res.Format != FormatDOCX {
		t.Fatalf("got %q (truncated %v, format %q), want %q", res.Text, res.Truncated, res.Format, want)
	}
}

func TestDocxNestedTableStaysInItsCell(t *testing.T) {
	body := `<w:tbl><w:tr><w:tc><w:p><w:r><w:t>outer</w:t></w:r></w:p>` +
		`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>inner</w:t></w:r></w:p></w:tc></w:tr></w:tbl></w:tc><w:tc><w:p><w:r><w:t>next</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`
	res := mustExtract(t, "n.docx", docxFile(t, body))
	if res.Text != "outer inner\tnext\n" {
		t.Fatalf("got %q", res.Text)
	}
}

func TestOutputIsTruncatedWithAMarkerNamingWhereItStopped(t *testing.T) {
	var body strings.Builder
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&body, `<w:p><w:r><w:t>paragraph number %d é</w:t></w:r></w:p>`, i)
	}
	lim := DefaultLimits()
	lim.MaxOutput = 301
	res, err := extract(t, "long.docx", docxFile(t, body.String()), lim)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || !strings.Contains(res.Text, "[Truncated: the output limit of 301 bytes.") || !strings.Contains(res.Text, "Reached paragraph") {
		t.Fatalf("got %q", res.Text)
	}
	body2 := strings.Index(res.Text, "\n\n[Truncated")
	if body2 > 301 || !strings.HasPrefix(res.Text, "paragraph number 1 é\n") {
		t.Fatalf("body is %d bytes: %q", body2, res.Text[:body2])
	}
	if !strings.Contains(res.Reached, "paragraph") {
		t.Fatalf("reached %q", res.Reached)
	}
}

type repeat struct {
	unit string
	n    int64
	off  int
}

func (r *repeat) Read(p []byte) (int, error) {
	if r.n <= 0 {
		return 0, io.EOF
	}
	n := 0
	for n < len(p) && r.n > 0 {
		c := copy(p[n:], r.unit[r.off:])
		c = int(min(int64(c), r.n))
		n += c
		r.n -= int64(c)
		r.off = (r.off + c) % len(r.unit)
	}
	return n, nil
}

func TestZipBombIsReadOnlyUpToTheLimits(t *testing.T) {
	unit := `<w:p><w:r><w:t>boom</w:t></w:r></w:p>`
	bomb := build(t, part{"word/document.xml", io.MultiReader(
		strings.NewReader(`<w:document `+wNS+`><w:body>`),
		&repeat{unit: unit, n: 600 << 20},
		strings.NewReader(`</w:body></w:document>`),
	)})
	if len(bomb) > 8<<20 {
		t.Fatalf("the bomb is %d bytes: not a good one", len(bomb))
	}
	start := time.Now()
	lim := DefaultLimits()
	lim.MaxOutput = 1 << 30
	res, err := extract(t, "bomb.docx", bomb, lim)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || !strings.Contains(res.Text, "the size limit for reading this file") {
		t.Fatalf("not truncated: %d bytes", len(res.Text))
	}
	if int64(len(res.Text)) > lim.MaxPartBytes {
		t.Fatalf("read %d bytes of text from a part limited to %d", len(res.Text), lim.MaxPartBytes)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestTooManyEntriesAreRefused(t *testing.T) {
	var parts []part
	for i := 0; i < 5000; i++ {
		parts = append(parts, str(fmt.Sprintf("f%d", i), ""))
	}
	_, err := extract(t, "many.docx", build(t, parts...), DefaultLimits())
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestDeeplyNestedXMLIsRefused(t *testing.T) {
	data := docxFile(t, strings.Repeat("<w:x>", 5000))
	_, err := extract(t, "deep.docx", data, DefaultLimits())
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v", err)
	}
}

func TestRefusals(t *testing.T) {
	lim := DefaultLimits()
	if _, err := extract(t, "a.docx", []byte("not a zip at all, but long enough to be looked at"), lim); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("not a zip: %v", err)
	}
	if _, err := extract(t, "a.docx", build(t, str("other.xml", "x")), lim); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("no document part: %v", err)
	}
	if _, err := extract(t, "a.txt", []byte("x"), lim); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("txt: %v", err)
	}
	lim.MaxInput = 10
	if _, err := extract(t, "a.docx", docxFile(t, ""), lim); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("input size: %v", err)
	}
}

func TestACancelledContextStopsTheRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	data := docxFile(t, `<w:p><w:r><w:t>x</w:t></w:r></w:p>`)
	_, err := Extract(ctx, "a.docx", bytes.NewReader(data), int64(len(data)), DefaultLimits())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestFormatsByExtension(t *testing.T) {
	for name, want := range map[string]string{"A.DOCX": FormatDOCX, "x/y.docx": FormatDOCX, "n.xlsx": "", "n.doc": "", "n.md": "", "docx": ""} {
		if got := Format(name); got != want {
			t.Fatalf("Format(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestAnOversizedOrMisplacedEntryListIsRefusedBeforeItIsParsed(t *testing.T) {
	var parts []part
	for i := 0; i < 4000; i++ {
		parts = append(parts, str(fmt.Sprintf("%0600d", i), ""))
	}
	if _, err := extract(t, "flood.docx", build(t, parts...), DefaultLimits()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a large list: %v", err)
	}
	data := docxFile(t, `<w:p><w:r><w:t>x</w:t></w:r></w:p>`)
	end := bytes.LastIndex(data, []byte(eocdSignature))
	data[end+16]++
	if _, err := extract(t, "moved.docx", data, DefaultLimits()); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a moved list: %v", err)
	}
}

func TestAStrayParagraphEndDoesNotRepeatText(t *testing.T) {
	s := &sink{max: 100}
	b := &textBlocks{s: s}
	b.startParagraph()
	b.write("once")
	b.endParagraph()
	b.endParagraph()
	if s.b.String() != "once\n" {
		t.Fatalf("got %q", s.b.String())
	}
}

func TestOneHugeTextNodeIsCut(t *testing.T) {
	res := mustExtract(t, "huge.docx", docxFile(t, `<w:p><w:r><w:t>`+strings.Repeat("é", 3<<20)+`</w:t></w:r></w:p>`))
	if len(res.Text) > maxCellText+200 || !utf8.ValidString(res.Text) || !res.Truncated || !strings.Contains(res.Text, "a piece of text over 32768 bytes was cut") {
		t.Fatalf("%d bytes, valid %v, truncated %v", len(res.Text), utf8.ValidString(res.Text), res.Truncated)
	}
}

func TestTrackedMovesAndDeletedRowsAreLeftOut(t *testing.T) {
	body := `<w:p><w:moveFrom><w:r><w:t>moved away</w:t></w:r></w:moveFrom><w:moveTo><w:r><w:t>moved here</w:t></w:r></w:moveTo></w:p>` +
		`<w:tbl><w:tr><w:trPr><w:del w:id="1"/></w:trPr><w:tc><w:p><w:r><w:t>removed row</w:t></w:r></w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:p><w:r><w:t>kept row</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`
	res := mustExtract(t, "tracked.docx", docxFile(t, body))
	if res.Text != "moved here\nkept row\n" {
		t.Fatalf("got %q", res.Text)
	}
}

func TestTextBufferedWhenTheSizeLimitEndsTheReadIsKept(t *testing.T) {
	body := `<w:p>` + strings.Repeat(`<w:r><w:t>word </w:t></w:r>`, 20000) + `</w:p>`
	lim := DefaultLimits()
	lim.MaxPartBytes = 20000
	res, err := extract(t, "long.docx", docxFile(t, body), lim)
	if err != nil || !res.Truncated || !strings.HasPrefix(res.Text, "word word word") || !strings.Contains(res.Text, "the size limit for reading this file") {
		t.Fatalf("%.80q %v", res.Text, err)
	}
}

type cancelAfter struct {
	r      io.ReaderAt
	cancel context.CancelFunc
	calls  int
}

func (c *cancelAfter) ReadAt(p []byte, off int64) (int, error) {
	c.calls++
	n, err := c.r.ReadAt(p, off)
	if c.calls == 1 {
		c.cancel()
	}
	return n, err
}

func TestAContextEndedWhileOpeningTheZipIsNotReportedAsADamagedFile(t *testing.T) {
	data := docxFile(t, `<w:p><w:r><w:t>x</w:t></w:r></w:p>`)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := Extract(ctx, "a.docx", &cancelAfter{r: bytes.NewReader(data), cancel: cancel}, int64(len(data)), DefaultLimits())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
