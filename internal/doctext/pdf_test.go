package doctext

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func deflate(t testing.TB, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type pdfFile struct {
	t    testing.TB
	buf  bytes.Buffer
	offs map[int]int
}

func newPDFFile(t testing.TB) *pdfFile {
	f := &pdfFile{t: t, offs: map[int]int{}}
	f.buf.WriteString("%PDF-1.7\n")
	return f
}

func (f *pdfFile) obj(n int, body string) {
	f.offs[n] = f.buf.Len()
	fmt.Fprintf(&f.buf, "%d 0 obj\n%s\nendobj\n", n, body)
}

func (f *pdfFile) stream(n int, dict string, data []byte) {
	f.offs[n] = f.buf.Len()
	fmt.Fprintf(&f.buf, "%d 0 obj\n<< %s /Length %d >>\nstream\n", n, dict, len(data))
	f.buf.Write(data)
	f.buf.WriteString("\nendstream\nendobj\n")
}

func (f *pdfFile) classic(size int, trailer string) []byte {
	start := f.buf.Len()
	fmt.Fprintf(&f.buf, "xref\n0 %d\n0000000000 65535 f \n", size)
	for n := 1; n < size; n++ {
		fmt.Fprintf(&f.buf, "%010d 00000 n \n", f.offs[n])
	}
	fmt.Fprintf(&f.buf, "trailer\n<< /Size %d %s >>\nstartxref\n%d\n%%%%EOF\n", size, trailer, start)
	return f.buf.Bytes()
}

const helloContent = "BT /F1 12 Tf 72 700 Td (Hello \\(PDF\\) World) Tj 0 -14 Td [(sec) -20 (ond) -400 (line)] TJ ET"

func simplePDF(t testing.TB, pages ...string) []byte {
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	var kids strings.Builder
	for i := range pages {
		fmt.Fprintf(&kids, "%d 0 R ", 10+i*2)
	}
	f.obj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d /Resources << /Font << /F1 3 0 R >> >> >>", kids.String(), len(pages)))
	f.obj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	for i, content := range pages {
		f.obj(10+i*2, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /Contents %d 0 R >>", 11+i*2))
		f.stream(11+i*2, "/Filter /FlateDecode", deflate(t, []byte(content)))
	}
	return f.classic(10+len(pages)*2, "/Root 1 0 R")
}

func openPDF(t testing.TB, data []byte) *pdfDoc {
	t.Helper()
	d := newPDF(context.Background(), data, DefaultLimits())
	if err := d.open(); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPDFObjectsAreFoundThroughTheXrefTable(t *testing.T) {
	d := openPDF(t, simplePDF(t, helloContent))
	root, ok := d.res(d.trailer["Root"]).(pdfDict)
	if !ok || root["Type"] != pdfName("Catalog") {
		t.Fatalf("root = %v", root)
	}
	pages := d.res(root["Pages"]).(pdfDict)
	kids := d.res(pages["Kids"]).([]any)
	page := d.res(kids[0]).(pdfDict)
	st, ok := d.res(page["Contents"]).(*pdfStream)
	if !ok {
		t.Fatalf("contents = %v", page["Contents"])
	}
	data, err := d.decode(st)
	if err != nil || string(data) != helloContent {
		t.Fatalf("content %q, %v", data, err)
	}
	if fonts := d.res(pages["Resources"]).(pdfDict)["Font"]; fonts == nil {
		t.Fatal("no fonts")
	}
}

func TestPDFStringsNamesAndNumbersAreParsed(t *testing.T) {
	l := &lexer{b: []byte("<< /A#20B (a\\(b\\)\\101\\n) /H <4a4B7> /N [1 -2.5 +3 .5 true null 7 0 R] /D << /X /Y >> >>")}
	o, err := l.object(0)
	if err != nil {
		t.Fatal(err)
	}
	d := o.(pdfDict)
	if string(d["A B"].(pdfString)) != "a(b)A\n" || string(d["H"].(pdfString)) != "JK\x70" {
		t.Fatalf("%q %q", d["A B"], d["H"])
	}
	n := d["N"].([]any)
	if n[0] != 1 || n[1] != -2.5 || n[2] != 3 || n[3] != 0.5 || n[4] != true || n[5] != nil || n[6] != pdfRef(7) {
		t.Fatalf("%#v", n)
	}
	if d["D"].(pdfDict)["X"] != pdfName("Y") {
		t.Fatal("nested dict")
	}
}

func TestPDFIntegersBeyondThirtyTwoBitsAreNotObjectNumbersOrGenerations(t *testing.T) {
	l := &lexer{b: []byte("[4294967303 0 R 7 65536 R 7 65535 R]")}
	o, err := l.object(0)
	if err != nil {
		t.Fatal(err)
	}
	n := o.([]any)
	if len(n) != 5 || n[0] != 4294967303.0 || n[1] != 0 || n[2] != 7 || n[3] != 65536 || n[4] != pdfRef(7) {
		t.Fatalf("%#v", n)
	}
}

func TestPDFHostileStructuresAreRefusedNotFollowed(t *testing.T) {
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [] /Count 0 >>")
	f.obj(5, "5 0 R")
	f.obj(6, "7 0 R")
	f.obj(7, "6 0 R")
	f.obj(8, strings.Repeat("[", 100000))
	data := f.classic(9, "/Root 1 0 R")
	d := newPDF(context.Background(), data, DefaultLimits())
	if err := d.open(); err != nil {
		t.Fatal(err)
	}
	if d.res(pdfRef(5)) != nil || d.res(pdfRef(6)) != nil {
		t.Fatal("a reference loop resolved")
	}
	if deep := d.res(pdfRef(8)); deep != nil {
		t.Fatalf("an object 100000 arrays deep was read: %T", deep)
	}
}

func TestPDFWithABrokenStructureIsRebuiltOrRefused(t *testing.T) {
	good := simplePDF(t, helloContent)
	cases := map[string][]byte{
		"no startxref":     bytes.ReplaceAll(good, []byte("startxref"), []byte("startxxxx")),
		"offset outside":   bytes.Replace(good, []byte("startxref\n"), []byte("startxref\n99999999"), 1),
		"xref count":       bytes.Replace(good, []byte("xref\n0 "), []byte("xref\n0 99999999"), 1),
		"self referencing": append(bytes.Clone(good[:bytes.LastIndex(good, []byte("trailer"))]), []byte("trailer\n<< /Size 2 /Prev 0 >>\nstartxref\n9\n%%EOF")...),
	}
	for name, data := range cases {
		d := newPDF(context.Background(), data, DefaultLimits())
		if err := d.open(); err != nil {
			t.Fatalf("%s should be rebuilt: %v", name, err)
		}
	}
	hopeless := map[string][]byte{"no objects": []byte("%PDF-1.7\nhello\n"), "no catalog": []byte("%PDF-1.7\n1 0 obj\n<< /A 1 >>\nendobj\n")}
	for name, data := range hopeless {
		d := newPDF(context.Background(), data, DefaultLimits())
		if err := d.open(); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [] /Count 0 >>")
	f.obj(3, "<< /Filter /Standard /V 1 >>")
	d := newPDF(context.Background(), f.classic(4, "/Root 1 0 R /Encrypt 3 0 R"), DefaultLimits())
	if err := d.open(); !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "encrypted") {
		t.Fatalf("encrypted: %v", err)
	}
}

func TestPDFFlateBombIsCutAtTheLimits(t *testing.T) {
	zeros := bytes.Repeat([]byte("BT ET "), 1<<20)
	var big bytes.Buffer
	zw := zlib.NewWriter(&big)
	for i := 0; i < 200; i++ {
		if _, err := zw.Write(zeros); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [] /Count 0 >>")
	f.stream(5, "/Filter /FlateDecode", big.Bytes())
	d := openPDF(t, f.classic(6, "/Root 1 0 R"))
	start := time.Now()
	data, err := d.decode(d.get(5).(*pdfStream))
	if int64(len(data)) > d.part+32<<10 || !d.hit || time.Since(start) > 30*time.Second {
		t.Fatalf("%d bytes, hit %v, %v, %v", len(data), d.hit, err, time.Since(start))
	}
	total := int64(len(data))
	var last error
	for i := 0; i < 10 && last == nil; i++ {
		more, err := d.decode(d.get(5).(*pdfStream))
		total += int64(len(more))
		last = err
	}
	if last == nil || total > 2*DefaultLimits().MaxTotalBytes+(1<<20) {
		t.Fatalf("repeated reads were not stopped: %d bytes, %v", total, last)
	}
}

func objStmPDF(t testing.TB) []byte {
	f := newPDFFile(t)
	inner := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 /Resources << /Font << /F1 << /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >> >> >> >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
	}
	var head, body strings.Builder
	for i, o := range inner {
		fmt.Fprintf(&head, "%d %d ", i+1, body.Len())
		body.WriteString(o + " ")
	}
	f.stream(4, "/Filter /FlateDecode", deflate(t, []byte(helloContent)))
	f.stream(5, fmt.Sprintf("/Type /ObjStm /N 3 /First %d /Filter /FlateDecode", head.Len()), deflate(t, []byte(head.String()+body.String())))
	xrefAt := f.buf.Len()
	row := func(kind byte, a, b int) []byte {
		return []byte{kind, byte(a >> 24 & 0xFF), byte(a >> 16 & 0xFF), byte(a >> 8 & 0xFF), byte(a & 0xFF), byte(b >> 8 & 0xFF), byte(b & 0xFF)}
	}
	rows := [][]byte{row(0, 0, 65535), row(2, 5, 0), row(2, 5, 1), row(2, 5, 2), row(1, f.offs[4], 0), row(1, f.offs[5], 0), row(1, xrefAt, 0)}
	var raw []byte
	prev := make([]byte, 7)
	for _, r := range rows {
		raw = append(raw, 2)
		for i := range r {
			raw = append(raw, r[i]-prev[i])
		}
		prev = r
	}
	f.stream(6, "/Type /XRef /Size 7 /W [1 4 2] /Root 1 0 R /Filter /FlateDecode /DecodeParms << /Predictor 12 /Columns 7 >>", deflate(t, raw))
	fmt.Fprintf(&f.buf, "startxref\n%d\n%%%%EOF\n", xrefAt)
	return f.buf.Bytes()
}

func contentOf(t testing.TB, d *pdfDoc) string {
	t.Helper()
	root := d.res(d.trailer["Root"]).(pdfDict)
	kids := d.res(d.res(root["Pages"]).(pdfDict)["Kids"]).([]any)
	page := d.res(kids[0]).(pdfDict)
	var out string
	switch c := d.res(page["Contents"]).(type) {
	case *pdfStream:
		data, _ := d.decode(c)
		out = string(data)
	case []any:
		for _, e := range c {
			data, _ := d.decode(d.res(e).(*pdfStream))
			out += string(data)
		}
	}
	return out
}

func TestPDFWithXrefAndObjectStreamsAndAPredictor(t *testing.T) {
	d := openPDF(t, objStmPDF(t))
	if got := contentOf(t, d); got != helloContent {
		t.Fatalf("got %q", got)
	}
}

func TestPDFWithADamagedXrefIsRebuilt(t *testing.T) {
	data := simplePDF(t, helloContent)
	i := bytes.LastIndex(data, []byte("startxref"))
	broken := append(append([]byte(nil), data[:i]...), []byte("startxref\n7\n%%EOF\n")...)
	broken = bytes.Replace(broken, []byte("0000000000 65535 f"), []byte("zzzzzzzzzz 65535 f"), 1)
	if got := contentOf(t, openPDF(t, broken)); got != helloContent {
		t.Fatalf("got %q", got)
	}
	noTrailer := bytes.Replace(data, []byte("trailer"), []byte("trailxx"), 1)
	noTrailer = bytes.Replace(noTrailer, []byte("startxref"), []byte("startxxxx"), 1)
	if got := contentOf(t, openPDF(t, noTrailer)); got != helloContent {
		t.Fatalf("without a trailer: %q", got)
	}
	stms := objStmPDF(t)
	j := bytes.LastIndex(stms, []byte("startxref"))
	if got := contentOf(t, openPDF(t, append(bytes.Clone(stms[:j]), []byte("startxref\n3\n%%EOF")...))); got != helloContent {
		t.Fatalf("object streams rebuilt: %q", got)
	}
}

func TestPDFFiltersASCIIHexAndASCII85(t *testing.T) {
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	f.obj(3, "<< /Type /Page /Contents [4 0 R 5 0 R] >>")
	f.stream(4, "/Filter /ASCIIHexDecode", []byte(fmt.Sprintf("%x>", "hex ")))
	f.stream(5, "/Filter [/ASCII85Decode /FlateDecode]", []byte(ascii85Of(deflate(t, []byte("eighty five")))))
	if got := contentOf(t, openPDF(t, f.classic(6, "/Root 1 0 R"))); got != "hex \x00eighty five" && got != "hex eighty five" {
		t.Fatalf("got %q", got)
	}
}

func ascii85Of(b []byte) string {
	var out strings.Builder
	for i := 0; i < len(b); i += 4 {
		chunk := b[i:min(i+4, len(b))]
		var v uint32
		for k := 0; k < 4; k++ {
			v <<= 8
			if k < len(chunk) {
				v |= uint32(chunk[k])
			}
		}
		var enc [5]byte
		for k := 4; k >= 0; k-- {
			enc[k] = byte(v%85) + '!'
			v /= 85
		}
		if len(chunk) == 4 && enc == [5]byte{'!', '!', '!', '!', '!'} {
			out.WriteByte('z')
			continue
		}
		out.Write(enc[:len(chunk)+1])
	}
	out.WriteString("~>")
	return out.String()
}

func TestPDFWithManyObjectsWithoutEndsStaysCheap(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n2 0 obj\n<< /Type /Pages /Kids [] /Count 0 >>\nendobj\n")
	for i := 0; i < 200000; i++ {
		fmt.Fprintf(&b, "%d 0 obj\n<< /Length 9 >>\nstream\n", 10+i)
	}
	start := time.Now()
	d := newPDF(context.Background(), b.Bytes(), DefaultLimits())
	err := d.open()
	if time.Since(start) > 20*time.Second {
		t.Fatalf("took %v (err %v)", time.Since(start), err)
	}
}

func mustPDF(t testing.TB, data []byte) Result {
	t.Helper()
	res, err := extract(t, "doc.pdf", data, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestPDFTextPerPageWithLinesAndSpaces(t *testing.T) {
	res := mustPDF(t, simplePDF(t, helloContent, "BT /F1 12 Tf 10 10 Td (Page two \\351t\\351) Tj ET"))
	want := "## Page 1\nHello (PDF) World\nsecond line\n\n## Page 2\nPage two été\n\n"
	if res.Text != want || res.Truncated || res.Format != FormatPDF {
		t.Fatalf("got %q, want %q", res.Text, want)
	}
}

func TestPDFFontsMapThroughToUnicodeAndDifferences(t *testing.T) {
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [4 0 R] /Count 1 /Resources << /Font << /F1 3 0 R /F2 7 0 R >> >> >>")
	f.obj(3, "<< /Type /Font /Subtype /Type0 /BaseFont /X /Encoding /Identity-H /ToUnicode 6 0 R /DescendantFonts [] >>")
	f.obj(4, "<< /Type /Page /Parent 2 0 R /Contents 5 0 R >>")
	f.stream(5, "", []byte("BT /F1 12 Tf 0 0 Td <000100020003> Tj 0 -20 Td /F2 12 Tf (A\\101B\\102) Tj ET"))
	f.stream(6, "", []byte("/CIDInit /ProcSet findresource begin 12 dict begin begincmap 1 begincodespacerange <0000> <FFFF> endcodespacerange "+
		"2 beginbfchar <0001> <0416> <0002> <D83DDE00> endbfchar 1 beginbfrange <0003> <0004> <0061> endbfrange endcmap"))
	f.obj(7, "<< /Type /Font /Subtype /Type1 /Encoding << /Type /Encoding /BaseEncoding /WinAnsiEncoding /Differences [65 /fi /eacute 66 /uni20AC] >> >>")
	res := mustPDF(t, f.classic(8, "/Root 1 0 R"))
	if res.Text != "## Page 1\nЖ😀a\nﬁﬁ€€\n\n" {
		t.Fatalf("got %q", res.Text)
	}
}

func TestPDFWithNoTextSaysSo(t *testing.T) {
	res := mustPDF(t, simplePDF(t, "q 100 0 0 100 0 0 cm /Im0 Do Q BI /W 1 /H 1 ID \x00\x01 EI"))
	if !strings.Contains(res.Text, "No text found") {
		t.Fatalf("got %q", res.Text)
	}
}

func TestPDFTruncatesWithThePageReached(t *testing.T) {
	var pages []string
	for i := 1; i <= 50; i++ {
		pages = append(pages, fmt.Sprintf("BT /F1 12 Tf 0 0 Td (text of page %d which is somewhat long) Tj ET", i))
	}
	lim := DefaultLimits()
	lim.MaxOutput = 200
	res, err := extract(t, "p.pdf", simplePDF(t, pages...), lim)
	if err != nil || !res.Truncated || !strings.HasPrefix(res.Reached, "page ") || !strings.Contains(res.Text, "Reached page") {
		t.Fatalf("%q %v", res.Text, err)
	}
}

func TestPDFPageTreeCyclesAndHugeCountsEndInOnePass(t *testing.T) {
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [3 0 R 2 0 R 4 0 R] /Count 1000000000 >>")
	f.obj(3, "<< /Type /Pages /Kids [2 0 R 3 0 R 4 0 R] /Count 2 >>")
	f.obj(4, "<< /Type /Page /Contents 5 0 R /Resources << /Font << /F1 << /Subtype /Type1 >> >> >> >>")
	f.stream(5, "", []byte("BT /F1 9 Tf (once) Tj ET"))
	if res := mustPDF(t, f.classic(6, "/Root 1 0 R")); res.Text != "## Page 1\nonce\n\n" {
		t.Fatalf("got %q", res.Text)
	}
}

func TestPDFReadStopsWithTheContext(t *testing.T) {
	data := simplePDF(t, helloContent)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Extract(ctx, "a.pdf", bytes.NewReader(data), int64(len(data)), DefaultLimits()); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestPDFTextOfObjectStreamsAndDamagedFiles(t *testing.T) {
	if res := mustPDF(t, objStmPDF(t)); res.Text != "## Page 1\nHello (PDF) World\nsecond line\n\n" {
		t.Fatalf("object streams: %q", res.Text)
	}
	data := simplePDF(t, helloContent)
	broken := bytes.Replace(data, []byte("startxref"), []byte("startxxxx"), 1)
	if res := mustPDF(t, broken); res.Text != "## Page 1\nHello (PDF) World\nsecond line\n\n" {
		t.Fatalf("damaged: %q", res.Text)
	}
}

func TestPDFRefusalsAndLimits(t *testing.T) {
	if _, err := extract(t, "a.pdf", []byte("not a pdf at all"), DefaultLimits()); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("not a pdf: %v", err)
	}
	lim := DefaultLimits()
	lim.MaxInput = 100
	if _, err := extract(t, "a.pdf", simplePDF(t, helloContent), lim); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size: %v", err)
	}
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [3 0 R 3 0 R] /Count 2 >>")
	f.obj(3, "<< /Type /Page /Contents 4 0 R >>")
	zeros := bytes.Repeat([]byte("BT ET "), 1<<20)
	var big bytes.Buffer
	zw := zlib.NewWriter(&big)
	for i := 0; i < 200; i++ {
		if _, err := zw.Write(zeros); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.stream(4, "/Filter /FlateDecode", big.Bytes())
	start := time.Now()
	res := mustPDF(t, f.classic(5, "/Root 1 0 R"))
	if !res.Truncated || !strings.Contains(res.Text, "the size limit for reading this file") || time.Since(start) > 30*time.Second {
		t.Fatalf("%q after %v", res.Text, time.Since(start))
	}
}

func TestPDFHostileStreamLengthIsNotFollowed(t *testing.T) {
	for _, length := range []string{"9223372036854775807", "9223372036854775800", "4000000000"} {
		f := newPDFFile(t)
		f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		f.obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
		f.obj(3, "<< /Type /Page /Contents 5 0 R /Resources << /Font << /F1 << /Subtype /Type1 >> >> >> >>")
		f.offs[5] = f.buf.Len()
		fmt.Fprintf(&f.buf, "5 0 obj\n<< /Length %s >>\nstream\nBT /F1 9 Tf (hi) Tj ET\nendstream\nendobj\n", length)
		if res := mustPDF(t, f.classic(6, "/Root 1 0 R")); res.Text != "## Page 1\nhi\n\n" {
			t.Fatalf("length %s: got %q", length, res.Text)
		}
	}
}

func TestPDFFlateBombWithDecodeParmsSaysItWasCut(t *testing.T) {
	zeros := bytes.Repeat([]byte("BT ET "), 1<<20)
	var big bytes.Buffer
	zw := zlib.NewWriter(&big)
	for i := 0; i < 200; i++ {
		if _, err := zw.Write(zeros); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	f.obj(3, "<< /Type /Page /Contents 5 0 R >>")
	f.stream(5, "/Filter /FlateDecode /DecodeParms << >>", big.Bytes())
	res := mustPDF(t, f.classic(6, "/Root 1 0 R"))
	if !res.Truncated || !strings.Contains(res.Text, "size limit") {
		t.Fatalf("truncated %v: %q", res.Truncated, res.Text)
	}
}

type failingContext struct {
	context.Context
	calls     int
	failAfter int
}

func (c *failingContext) Err() error {
	c.calls++
	if c.calls > c.failAfter {
		return context.DeadlineExceeded
	}
	return nil
}

func TestPDFDeadlineDuringARebuildIsADeadlineNotADamagedFile(t *testing.T) {
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [] /Count 0 >>")
	for i := 0; i < 200; i++ {
		f.obj(20+i, "<< >>")
	}
	data := bytes.Replace(f.classic(3, "/Root 1 0 R"), []byte("startxref"), []byte("startxxxx"), 1)
	counter := &failingContext{Context: context.Background(), failAfter: 1 << 30}
	if _, err := Extract(counter, "a.pdf", bytes.NewReader(data), int64(len(data)), DefaultLimits()); err != nil || counter.calls < 100 {
		t.Fatalf("calls %d, err %v", counter.calls, err)
	}
	ctx := &failingContext{Context: context.Background(), failAfter: 20}
	if _, err := Extract(ctx, "a.pdf", bytes.NewReader(data), int64(len(data)), DefaultLimits()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestPDFObjectStreamsCannotGrowTheTableBeyondItsCap(t *testing.T) {
	const inner = maxRebuilt + 50000
	var head, body bytes.Buffer
	for i := 0; i < inner; i++ {
		fmt.Fprintf(&head, "%d %d ", 1000+i, body.Len())
		body.WriteString("0 ")
	}
	f := newPDFFile(t)
	f.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	f.obj(2, "<< /Type /Pages /Kids [] /Count 0 >>")
	f.stream(3, fmt.Sprintf("/Type /ObjStm /N %d /First %d /Filter /FlateDecode", inner, head.Len()), deflate(t, append(head.Bytes(), body.Bytes()...)))
	data := bytes.Replace(f.classic(4, "/Root 1 0 R"), []byte("startxref"), []byte("startxxxx"), 1)
	d := newPDF(context.Background(), data, DefaultLimits())
	if err := d.open(); err != nil {
		t.Fatal(err)
	}
	if len(d.xref) > maxRebuilt {
		t.Fatalf("%d entries, at most %d are kept", len(d.xref), maxRebuilt)
	}
}
