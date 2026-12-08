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
	if _, err := extract(t, "a.xlsx", build(t, str("other.xml", "x")), lim); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("no workbook: %v", err)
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
	for name, want := range map[string]string{"A.DOCX": FormatDOCX, "x/y.xlsx": FormatXLSX, "z.pptx": FormatPPTX, "n.doc": "", "n.md": "", "docx": ""} {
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

func sheetXML(rows string) string {
	return `<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` + rows + `</sheetData></worksheet>`
}

func workbook(t testing.TB, sheets map[string]string, order []string, shared string) []byte {
	var wb, rels strings.Builder
	wb.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`)
	rels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	var parts []part
	for i, name := range order {
		file := fmt.Sprintf("worksheets/sheet%d.xml", i+1)
		fmt.Fprintf(&wb, `<sheet name=%q sheetId="%d" r:id="rId%d"/>`, name, i+1, i+1)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="%s"/>`, i+1, file)
		parts = append(parts, str("xl/"+file, sheets[name]))
	}
	wb.WriteString(`</sheets></workbook>`)
	rels.WriteString(`<Relationship Id="rIdS" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/></Relationships>`)
	parts = append(parts, str("xl/workbook.xml", wb.String()), str("xl/_rels/workbook.xml.rels", rels.String()),
		str("xl/sharedStrings.xml", `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`+shared+`</sst>`))
	return build(t, parts...)
}

func TestXlsxSheetsAsTabSeparatedRows(t *testing.T) {
	data := workbook(t, map[string]string{
		"Sales": sheetXML(`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="D1"><v>42.5</v></c></row>` +
			`<row r="2"><c r="A2" t="inlineStr"><is><t>inline</t></is></c><c r="C2" t="b"><v>1</v></c></row>` +
			`<row r="3"/>` +
			`<row r="4"><c r="B4" t="str"><v>formula text</v></c><c r="C4" t="e"><v>#DIV/0!</v></c></row>`),
		"Other": sheetXML(`<row r="1"><c r="A1" t="s"><v>2</v></c></row>`),
	}, []string{"Sales", "Other"}, `<si><t>Name</t></si><si><r><t>Tot</t></r><r><t>al</t></r><rPh><t>phonetic</t></rPh></si><si><t>a	b</t></si>`)
	res := mustExtract(t, "book.xlsx", data)
	want := "## Sheet: Sales\nName\tTotal\t\t42.5\ninline\t\tTRUE\n\tformula text\t#DIV/0!\n## Sheet: Other\na b\n"
	if res.Text != want || res.Truncated {
		t.Fatalf("got %q (truncated %v), want %q", res.Text, res.Truncated, want)
	}
}

func TestXlsxHugeSheetStaysWithinRowAndColumnLimits(t *testing.T) {
	var rows strings.Builder
	for r := 1; r <= 30000; r++ {
		fmt.Fprintf(&rows, `<row r="%d"><c r="A%d"><v>%d</v></c><c r="XFD%d"><v>far</v></c></row>`, r, r, r, r)
	}
	data := workbook(t, map[string]string{"Big": sheetXML(rows.String())}, []string{"Big"}, "")
	lim := DefaultLimits()
	lim.MaxRows = 500
	res, err := extract(t, "big.xlsx", data, lim)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || strings.Count(res.Text, "\n") > 520 || strings.Contains(res.Text, "far") {
		t.Fatalf("lines %d truncated %v far %v", strings.Count(res.Text, "\n"), res.Truncated, strings.Contains(res.Text, "far"))
	}
	if !strings.Contains(res.Text, "is cut before row 501") || !strings.Contains(res.Text, "more than 256 columns") {
		t.Fatalf("no notes in %q", res.Text[len(res.Text)-300:])
	}
}

func TestXlsxManySharedStringsAreCapped(t *testing.T) {
	var shared, row strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&shared, `<si><t>s%d</t></si>`, i)
		fmt.Fprintf(&row, `<c r="%c1" t="s"><v>%d</v></c>`, 'A'+i%26, i)
	}
	data := workbook(t, map[string]string{"S": sheetXML(`<row r="1">` + row.String() + `</row>`)}, []string{"S"}, shared.String())
	lim := DefaultLimits()
	lim.MaxSharedString = 10
	res, err := extract(t, "s.xlsx", data, lim)
	if err != nil || !res.Truncated || !strings.Contains(res.Text, "shared text was over the limit") {
		t.Fatalf("%q %v", res.Text, err)
	}
}

func pptxFile(t testing.TB, order []int, slides map[int]string) []byte {
	var pres, rels strings.Builder
	pres.WriteString(`<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:sldIdLst>`)
	rels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	var parts []part
	for i, n := range order {
		fmt.Fprintf(&pres, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, i+1)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="x/slide" Target="slides/slide%d.xml"/>`, i+1, n)
	}
	for n, body := range slides {
		parts = append(parts, str(fmt.Sprintf("ppt/slides/slide%d.xml", n), `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree>`+body+`</p:spTree></p:cSld></p:sld>`))
	}
	pres.WriteString(`</p:sldIdLst></p:presentation>`)
	rels.WriteString(`</Relationships>`)
	parts = append(parts, str("ppt/presentation.xml", pres.String()), str("ppt/_rels/presentation.xml.rels", rels.String()))
	return build(t, parts...)
}

func TestPptxSlidesInPresentationOrderWithNumbers(t *testing.T) {
	data := pptxFile(t, []int{2, 1}, map[int]string{
		1: `<p:sp><p:txBody><a:p><a:r><a:t>Second in deck</a:t></a:r></a:p><a:p/></p:txBody></p:sp>`,
		2: `<p:sp><p:txBody><a:p><a:r><a:t>Hello</a:t></a:r><a:br/><a:r><a:t>world</a:t></a:r></a:p></p:txBody></p:sp>` +
			`<a:tbl><a:tr><a:tc><a:txBody><a:p><a:r><a:t>c1</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>c2</a:t></a:r></a:p></a:txBody></a:tc></a:tr></a:tbl>`,
	})
	res := mustExtract(t, "deck.pptx", data)
	want := "## Slide 1\nHello\nworld\nc1\tc2\n## Slide 2\nSecond in deck\n"
	if res.Text != want || res.Truncated {
		t.Fatalf("got %q, want %q", res.Text, want)
	}
}

func TestPptxWithoutPresentationPartFallsBackToSlideNames(t *testing.T) {
	body := func(s string) string {
		return `<p:sld xmlns:p="x" xmlns:a="y"><a:p><a:r><a:t>` + s + `</a:t></a:r></a:p></p:sld>`
	}
	data := build(t, str("ppt/slides/slide10.xml", body("ten")), str("ppt/slides/slide2.xml", body("two")))
	res := mustExtract(t, "deck.pptx", data)
	if res.Text != "## Slide 1\ntwo\n## Slide 2\nten\n" {
		t.Fatalf("got %q", res.Text)
	}
}

func TestTotalBudgetCoversEveryPartRead(t *testing.T) {
	sheet := func() string {
		return sheetXML(`<row r="1"><c r="A1"><v>1</v></c></row>`) + strings.Repeat(" ", 3<<20)
	}
	data := workbook(t, map[string]string{"A": sheet(), "B": sheet(), "C": sheet(), "D": sheet()}, []string{"A", "B", "C", "D"}, "")
	lim := DefaultLimits()
	lim.MaxTotalBytes = 7 << 20
	res, err := extract(t, "t.xlsx", data, lim)
	if err != nil || !res.Truncated || strings.Contains(res.Text, "## Sheet: D") || !strings.Contains(res.Text, "## Sheet: C") {
		t.Fatalf("%q %v", res.Text, err)
	}
}

func workbookParts(sheetTags, relTags string) []part {
	return []part{
		str("xl/workbook.xml", `<workbook xmlns="m" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`+sheetTags+`</sheets></workbook>`),
		str("xl/_rels/workbook.xml.rels", `<Relationships>`+relTags+`</Relationships>`),
	}
}

func TestALongSheetNameAndManySheetsMissingStayBounded(t *testing.T) {
	var sheets, rels strings.Builder
	fmt.Fprintf(&sheets, `<sheet name=%q r:id="rId0"/>`, strings.Repeat("n", 3<<20))
	rels.WriteString(`<Relationship Id="rId0" Type="x/worksheet" Target="worksheets/none.xml"/>`)
	for i := 1; i < 6000; i++ {
		fmt.Fprintf(&sheets, `<sheet name="s%d" r:id="rId%d"/>`, i, i)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="x/worksheet" Target="worksheets/none%d.xml"/>`, i, i)
	}
	res := mustExtract(t, "names.xlsx", build(t, workbookParts(sheets.String(), rels.String())...))
	if len(res.Text) > 128<<10 || len(res.Reached) > 200 || !res.Truncated || !strings.Contains(res.Text, "more limits") {
		t.Fatalf("text %d bytes, reached %d bytes", len(res.Text), len(res.Reached))
	}
}

func TestExternalAbsoluteAndEscapingRelationshipsReadNothingOutsideTheirPlace(t *testing.T) {
	parts := workbookParts(
		`<sheet name="Ext" r:id="a"/><sheet name="Up" r:id="b"/><sheet name="Abs" r:id="c"/>`,
		`<Relationship Id="a" Type="x/worksheet" Target="http://example.com/sheet.xml" TargetMode="External"/>`+
			`<Relationship Id="b" Type="x/worksheet" Target="../../../secret.xml"/>`+
			`<Relationship Id="c" Type="x/worksheet" Target="/xl/worksheets/real.xml"/>`)
	parts = append(parts, str("xl/worksheets/real.xml", sheetXML(`<row r="1"><c r="A1"><v>1</v></c></row>`)), str("secret.xml", "x"))
	res := mustExtract(t, "rels.xlsx", build(t, parts...))
	if !strings.Contains(res.Text, "## Sheet: Abs\n1\n") || strings.Contains(res.Text, "## Sheet: Ext") || !strings.Contains(res.Text, `sheet "Up" is missing`) {
		t.Fatalf("got %q", res.Text)
	}
}

func TestAMissingWorksheetIsNamedAndTheRestIsRead(t *testing.T) {
	parts := workbookParts(`<sheet name="Gone" r:id="a"/><sheet name="Here" r:id="b"/>`,
		`<Relationship Id="a" Type="x/worksheet" Target="worksheets/gone.xml"/><Relationship Id="b" Type="x/worksheet" Target="worksheets/here.xml"/>`)
	parts = append(parts, str("xl/worksheets/here.xml", sheetXML(`<row><c t="inlineStr"><is><t>a</t></is></c><c><v>2</v></c></row><row><c r="C2"><v>3</v></c></row>`)))
	res := mustExtract(t, "gone.xlsx", build(t, parts...))
	if !res.Truncated || !strings.Contains(res.Text, "## Sheet: Here\na\t2\n\t\t3\n") || !strings.Contains(res.Text, `sheet "Gone" is missing from the file`) {
		t.Fatalf("got %q", res.Text)
	}
}

func TestTheSharedStringsRelationshipIsChosenTheSameWayEveryTime(t *testing.T) {
	parts := workbookParts(`<sheet name="S" r:id="w"/>`,
		`<Relationship Id="w" Type="x/worksheet" Target="worksheets/s.xml"/>`+
			`<Relationship Id="rId9" Type="http://x/sharedStrings" Target="nine.xml"/><Relationship Id="rId1" Type="http://x/sharedStrings" Target="one.xml"/>`)
	parts = append(parts, str("xl/worksheets/s.xml", sheetXML(`<row r="1"><c r="A1" t="s"><v>0</v></c></row>`)),
		str("xl/one.xml", `<sst><si><t>one</t></si></sst>`), str("xl/nine.xml", `<sst><si><t>nine</t></si></sst>`))
	data := build(t, parts...)
	for i := 0; i < 40; i++ {
		if res := mustExtract(t, "s.xlsx", data); res.Text != "## Sheet: S\none\n" {
			t.Fatalf("run %d: %q", i, res.Text)
		}
	}
}

func TestSlidesWithoutNumbersKeepOneOrder(t *testing.T) {
	body := func(s string) string {
		return `<p:sld xmlns:p="x" xmlns:a="y"><a:p><a:r><a:t>` + s + `</a:t></a:r></a:p></p:sld>`
	}
	data := build(t, str("ppt/slides/slideY.xml", body("y")), str("ppt/slides/slideX.xml", body("x")), str("ppt/slides/slideZ.xml", body("z")))
	for i := 0; i < 40; i++ {
		if res := mustExtract(t, "d.pptx", data); res.Text != "## Slide 1\nx\n## Slide 2\ny\n## Slide 3\nz\n" {
			t.Fatalf("run %d: %q", i, res.Text)
		}
	}
}

func TestReachedNamesTheSheetRowAndTheSlide(t *testing.T) {
	var rows strings.Builder
	for r := 1; r <= 100; r++ {
		fmt.Fprintf(&rows, `<row r="%d"><c r="A%d"><v>value %d</v></c></row>`, r, r, r)
	}
	lim := DefaultLimits()
	lim.MaxOutput = 120
	res, err := extract(t, "r.xlsx", workbook(t, map[string]string{"Data": sheetXML(rows.String())}, []string{"Data"}, ""), lim)
	if err != nil || !res.Truncated || !strings.HasPrefix(res.Reached, `sheet "Data" row `) || !strings.Contains(res.Text, "Reached sheet \"Data\" row ") {
		t.Fatalf("%q %q %v", res.Reached, res.Text, err)
	}
	slide := `<a:p><a:r><a:t>` + strings.Repeat("w", 60) + `</a:t></a:r></a:p>`
	lim.MaxOutput = 100
	res, err = extract(t, "r.pptx", pptxFile(t, []int{1, 2, 3}, map[int]string{1: slide, 2: slide, 3: slide}), lim)
	if err != nil || !res.Truncated || res.Reached != "slide 2" {
		t.Fatalf("%q %v", res.Reached, err)
	}
}

func TestAnExactlyUsedTotalBudgetIsReportedNotSilent(t *testing.T) {
	data := workbook(t, map[string]string{"A": sheetXML(`<row r="1"><c r="A1"><v>1</v></c></row>`)}, []string{"A"}, "")
	probe, err := openArchive(context.Background(), bytes.NewReader(data), int64(len(data)), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	sheets, sharedPath, err := workbookSheets(probe)
	if err != nil || len(sheets) != 1 {
		t.Fatal(sheets, err)
	}
	if err := (&sharedStrings{}).load(probe, sharedPath, DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	lim := DefaultLimits()
	lim.MaxTotalBytes -= probe.b.left
	res, err := extract(t, "b.xlsx", data, lim)
	if err != nil || !res.Truncated || !strings.Contains(res.Text, "the size limit for reading this file") {
		t.Fatalf("%q %v", res.Text, err)
	}
}

func TestPptxSlideListedButMissingIsNamed(t *testing.T) {
	data := pptxFile(t, []int{1, 2, 3}, map[int]string{
		1: `<p:sp><p:txBody><a:p><a:r><a:t>one</a:t></a:r></a:p></p:txBody></p:sp>`,
		3: `<p:sp><p:txBody><a:p><a:r><a:t>three</a:t></a:r></a:p></p:txBody></p:sp>`,
	})
	res := mustExtract(t, "deck.pptx", data)
	if !strings.HasPrefix(res.Text, "## Slide 1\none\n## Slide 2\n## Slide 3\nthree\n") || !strings.Contains(res.Text, "slide 2 is missing from the file") {
		t.Fatalf("got %q", res.Text)
	}
}

func TestPptxWhoseListedSlidesAreAllMissingFallsBackToSlideNames(t *testing.T) {
	data := build(t, str("ppt/presentation.xml", `<p:presentation xmlns:p="x" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst></p:presentation>`),
		str("ppt/_rels/presentation.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="x/slide" Target="slides/slide9.xml"/></Relationships>`),
		str("ppt/slides/slide1.xml", `<p:sld xmlns:p="x" xmlns:a="y"><a:p><a:r><a:t>real</a:t></a:r></a:p></p:sld>`))
	res := mustExtract(t, "deck.pptx", data)
	if res.Text != "## Slide 1\nreal\n" {
		t.Fatalf("got %q", res.Text)
	}
}

func TestXlsxSharedTextMissingFromTheFileIsNotCalledOverTheLimit(t *testing.T) {
	data := workbook(t, map[string]string{"S": sheetXML(`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>5</v></c></row>`)}, []string{"S"}, `<si><t>only</t></si>`)
	res := mustExtract(t, "s.xlsx", data)
	if !strings.Contains(res.Text, "some shared text is missing from the file") || strings.Contains(res.Text, "over the limit") {
		t.Fatalf("got %q", res.Text)
	}
}

func TestRelationshipsStopAtTheirCap(t *testing.T) {
	var rels strings.Builder
	rels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 0; i < maxRelationships+500; i++ {
		fmt.Fprintf(&rels, `<Relationship Id="r%d" Target="x"/>`, i)
	}
	rels.WriteString(`</Relationships>`)
	data := build(t, str("ppt/_rels/presentation.xml.rels", rels.String()))
	a, err := openArchive(context.Background(), bytes.NewReader(data), int64(len(data)), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.relationships("ppt/_rels/presentation.xml.rels")
	if err != nil || len(got) != maxRelationships {
		t.Fatalf("len %d err %v", len(got), err)
	}
}

type cancelOnCheck struct {
	context.Context
	left int
}

func (c *cancelOnCheck) Err() error {
	if c.left <= 0 {
		return context.Canceled
	}
	c.left--
	return nil
}

func TestACancelAnywhereInAReadIsACancelNeverASizeLimit(t *testing.T) {
	files := map[string][]byte{
		"b.xlsx": workbook(t, map[string]string{
			"A": sheetXML(`<row r="1"><c r="A1"><v>1</v></c></row>`),
			"B": sheetXML(`<row r="1"><c r="A1"><v>2</v></c></row>`),
		}, []string{"A", "B"}, ""),
		"d.pptx": pptxFile(t, []int{1, 2}, map[int]string{
			1: `<p:sp><p:txBody><a:p><a:r><a:t>one</a:t></a:r></a:p></p:txBody></p:sp>`,
			2: `<p:sp><p:txBody><a:p><a:r><a:t>two</a:t></a:r></a:p></p:txBody></p:sp>`,
		}),
	}
	for name, data := range files {
		for n := 0; n < 400; n++ {
			ctx := &cancelOnCheck{Context: context.Background(), left: n}
			res, err := Extract(ctx, name, bytes.NewReader(data), int64(len(data)), DefaultLimits())
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("%s after %d checks: err %v", name, n, err)
				}
				continue
			}
			if strings.Contains(res.Text, "size limit") {
				t.Fatalf("%s after %d checks: a cancel was reported as the size limit: %q", name, n, res.Text)
			}
		}
	}
}
