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

func TestPDFWithABrokenStructureIsRefused(t *testing.T) {
	good := simplePDF(t, helloContent)
	cases := map[string][]byte{
		"no startxref":     bytes.ReplaceAll(good, []byte("startxref"), []byte("startxxxx")),
		"offset outside":   bytes.Replace(good, []byte("startxref\n"), []byte("startxref\n99999999"), 1),
		"xref count":       bytes.Replace(good, []byte("xref\n0 "), []byte("xref\n0 99999999"), 1),
		"self referencing": append(bytes.Clone(good[:bytes.LastIndex(good, []byte("trailer"))]), []byte("trailer\n<< /Size 2 /Prev 0 >>\nstartxref\n9\n%%EOF")...),
	}
	for name, data := range cases {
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
