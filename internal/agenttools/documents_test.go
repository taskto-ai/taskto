package agenttools

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
)

func zipOf(t *testing.T, files map[string]io.Reader) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(fw, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const docxHead = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`

func docxOf(t *testing.T, paragraphs ...string) []byte {
	var b strings.Builder
	b.WriteString(docxHead)
	for _, p := range paragraphs {
		b.WriteString("<w:p><w:r><w:t>" + p + "</w:t></w:r></w:p>")
	}
	b.WriteString("</w:body></w:document>")
	return zipOf(t, map[string]io.Reader{"word/document.xml": strings.NewReader(b.String())})
}

func (w *world) putFile(space int64, user int64, name string, data []byte) {
	w.t.Helper()
	by := knowledge.Author{Name: "Alice", Email: "alice@example.com"}
	if _, err := w.kb.PutFile(context.Background(), access.Space{ID: space, WorkspaceID: w.one, Access: access.Write}, name, bytes.NewReader(data), "", by, ""); err != nil {
		w.t.Fatal(err)
	}
}

func TestReadDocReturnsTheTextOfOfficeFiles(t *testing.T) {
	w := newWorld(t)
	w.putFile(w.alicePrivate, w.alice, "files/report.docx", docxOf(t, "Quarterly report", "Revenue grew"))

	xlsx := zipOf(t, map[string]io.Reader{
		"xl/workbook.xml":            strings.NewReader(`<workbook xmlns="m" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Q1" r:id="rId1"/></sheets></workbook>`),
		"xl/_rels/workbook.xml.rels": strings.NewReader(`<Relationships><Relationship Id="rId1" Type="x/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`),
		"xl/worksheets/sheet1.xml":   strings.NewReader(`<worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>item</t></is></c><c r="B1"><v>7</v></c></row></sheetData></worksheet>`),
	})
	w.putFile(w.alicePrivate, w.alice, "files/book.xlsx", xlsx)
	pptx := zipOf(t, map[string]io.Reader{
		"ppt/slides/slide1.xml": strings.NewReader(`<p:sld xmlns:p="p" xmlns:a="a"><a:p><a:r><a:t>Kickoff</a:t></a:r></a:p></p:sld>`),
	})
	w.putFile(w.alicePrivate, w.alice, "files/deck.pptx", pptx)

	args := func(path string) map[string]any { return map[string]any{"space_id": w.alicePrivate, "path": path} }
	got := w.ok(w.aliceConv, "read_doc", args("files/report.docx"))
	if got["content"] != "Quarterly report\nRevenue grew\n" || got["format"] != "docx" || got["truncated"] != nil || got["next_offset"] != nil || got["path"] != "files/report.docx" {
		t.Fatalf("docx: %v", got)
	}
	if got := w.ok(w.aliceConv, "read_doc", args("files/book.xlsx")); got["content"] != "## Sheet: Q1\nitem\t7\n" || got["format"] != "xlsx" {
		t.Fatalf("xlsx: %v", got)
	}
	if got := w.ok(w.aliceConv, "read_doc", args("files/deck.pptx")); got["content"] != "## Slide 1\nKickoff\n" || got["format"] != "pptx" {
		t.Fatalf("pptx: %v", got)
	}
}

func TestReadDocOfOfficeFilesComesInPiecesAndSaysWhenTruncated(t *testing.T) {
	w := newWorld(t)
	var paragraphs []string
	for i := 1; i <= 16000; i++ {
		paragraphs = append(paragraphs, fmt.Sprintf("Paragraph %d of a long Ünïcode report, long enough to fill many pieces.", i))
	}
	w.putFile(w.alicePrivate, w.alice, "long.docx", docxOf(t, paragraphs...))
	var read strings.Builder
	offset, pieces := 0, 0
	var last map[string]any
	for {
		last = w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "long.docx", "offset": offset})
		piece := last["content"].(string)
		if len(piece) > readChunk {
			t.Fatalf("a piece of %d bytes", len(piece))
		}
		read.WriteString(piece)
		pieces++
		next, more := last["next_offset"]
		if !more {
			break
		}
		offset = int(next.(float64))
	}
	if pieces < 8 || !strings.HasPrefix(read.String(), "Paragraph 1 of") {
		t.Fatalf("%d pieces", pieces)
	}
	if last["truncated"] != true || !strings.HasPrefix(last["reached"].(string), "paragraph ") || !strings.Contains(read.String(), "[Truncated: the output limit of 1048576 bytes.") {
		t.Fatalf("last piece: %v", last)
	}
	if read.Len() > 1<<20+400 {
		t.Fatalf("read %d bytes", read.Len())
	}
	w.status(http.StatusBadRequest, w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "long.docx", "offset": read.Len() + 1})
}

func TestReadDocOfOfficeFilesChecksTheCallersAccess(t *testing.T) {
	w := newWorld(t)
	w.putFile(w.bobPrivate, w.bob, "secret.docx", docxOf(t, "Bob's salary"))
	w.putFile(w.shared, w.alice, "team.docx", docxOf(t, "Team plan"))
	for _, space := range []int64{w.bobPrivate, w.alicePrivate2, w.alicePrivate2 + 1000} {
		out := w.status(http.StatusNotFound, w.aliceConv, "read_doc", map[string]any{"space_id": space, "path": "secret.docx"})
		if out["error"] != "not found" || strings.Contains(fmt.Sprint(out), "salary") {
			t.Fatalf("space %d: %v", space, out)
		}
	}
	if got := w.ok(w.bobConv, "read_doc", map[string]any{"space_id": w.shared, "path": "team.docx"}); got["content"] != "Team plan\n" {
		t.Fatalf("a viewer's read: %v", got)
	}
	if got := w.ok(w.bobConv, "read_doc", map[string]any{"space_id": w.bobPrivate, "path": "secret.docx"}); got["content"] != "Bob's salary\n" {
		t.Fatalf("the owner's read: %v", got)
	}
}

func TestReadDocOfAHostileOfficeFileStaysWithinLimits(t *testing.T) {
	w := newWorld(t)
	unit := "<w:p><w:r><w:t>boom</w:t></w:r></w:p>"
	bomb := zipOf(t, map[string]io.Reader{"word/document.xml": io.MultiReader(
		strings.NewReader(docxHead), &unitReader{unit: unit, n: 300 << 20}, strings.NewReader("</w:body></w:document>"),
	)})
	w.putFile(w.alicePrivate, w.alice, "bomb.docx", bomb)
	out := w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "bomb.docx"})
	if out["truncated"] != true || len(out["content"].(string)) > readChunk {
		t.Fatalf("bomb: truncated %v, %d bytes", out["truncated"], len(out["content"].(string)))
	}

	w.putFile(w.alicePrivate, w.alice, "broken.docx", []byte("this is not a zip file, it only has the name of one"))
	if out := w.status(http.StatusBadRequest, w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "broken.docx"}); !strings.Contains(fmt.Sprint(out["error"]), "broken.docx") {
		t.Fatalf("broken: %v", out)
	}
}

type unitReader struct {
	unit string
	n    int64
	off  int
}

func (r *unitReader) Read(p []byte) (int, error) {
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

func TestReadDocStillRefusesOtherBinaries(t *testing.T) {
	w := newWorld(t)
	w.putFile(w.alicePrivate, w.alice, "old.doc", []byte{0xD0, 0xCF, 0x11, 0xE0, 0, 0, 1})
	w.putFile(w.alicePrivate, w.alice, "pack.zip", zipOf(t, map[string]io.Reader{"a.txt": strings.NewReader("a")}))
	w.putFile(w.alicePrivate, w.alice, "clip.mp4", bytes.Repeat([]byte{1, 0, 2}, 100))
	for _, name := range []string{"old.doc", "pack.zip", "clip.mp4"} {
		w.status(http.StatusBadRequest, w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": name})
	}
}

func TestReadDocOfAWordFileAtAnOlderCommitAndLargeAndByOffset(t *testing.T) {
	w := newWorld(t)
	w.putFile(w.alicePrivate, w.alice, "plan.docx", docxOf(t, "first draft"))
	history := w.ok(w.aliceConv, "doc_history", map[string]any{"space_id": w.alicePrivate, "path": "plan.docx"})["commits"].([]any)
	oldest := history[len(history)-1].(map[string]any)["commit"]
	current := w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "plan.docx"})
	if _, err := w.kb.PutFile(context.Background(), access.Space{ID: w.alicePrivate, WorkspaceID: w.one, Access: access.Write}, "plan.docx",
		bytes.NewReader(docxOf(t, "second draft")), current["version"].(string), knowledge.Author{Name: "Alice", Email: "alice@example.com"}, ""); err != nil {
		t.Fatal(err)
	}
	if got := w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "plan.docx", "at": oldest}); got["content"] != "first draft\n" || got["at"] != oldest {
		t.Fatalf("at: %v", got)
	}
	got := w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "plan.docx"})
	if got["content"] != "second draft\n" || int(got["size"].(float64)) != len("second draft\n") || int(got["file_size"].(float64)) <= len("second draft\n") {
		t.Fatalf("now: %v", got)
	}

	w.putFile(w.alicePrivate, w.alice, "accents.docx", docxOf(t, "é"))
	w.status(http.StatusBadRequest, w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "accents.docx", "offset": 1})
	if got := w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "accents.docx", "offset": 2}); got["content"] != "\n" {
		t.Fatalf("offset 2: %v", got)
	}

	var big bytes.Buffer
	zw := zip.NewWriter(&big)
	fw, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(fw, docxHead+"<w:p><w:r><w:t>kept outside git</w:t></w:r></w:p></w:body></w:document>"); err != nil {
		t.Fatal(err)
	}
	pad, err := zw.CreateHeader(&zip.FileHeader{Name: "padding.bin", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(pad, zeroReader{}, 52<<20); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	w.putFile(w.alicePrivate, w.alice, "large.docx", big.Bytes())
	page := w.ok(w.aliceConv, "list_docs", map[string]any{"space_id": w.alicePrivate})["docs"].([]any)
	unversioned := false
	for _, d := range page {
		if d.(map[string]any)["path"] == "large.docx" && d.(map[string]any)["versioned"] == false {
			unversioned = true
		}
	}
	if !unversioned {
		t.Fatalf("large.docx is not an unversioned file: %v", page)
	}
	if got := w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "large.docx"}); got["content"] != "kept outside git\n" {
		t.Fatalf("large: %v", got)
	}

	w.putFile(w.alicePrivate, w.alice, "locked.docx", append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, make([]byte, 600)...))
	if out := w.status(http.StatusBadRequest, w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "locked.docx"}); !strings.Contains(fmt.Sprint(out["error"]), "encrypted") {
		t.Fatalf("encrypted: %v", out)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func pdfOf(text string) []byte {
	content := "BT /F1 12 Tf 72 700 Td (" + text + ") Tj ET"
	return []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n" +
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 /Resources << /Font << /F1 << /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >> >> >> >>\nendobj\n" +
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>\nendobj\n" +
		fmt.Sprintf("4 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%%%EOF\n", len(content), content))
}

func TestReadDocReturnsTheTextOfAPDFForItsOwnerOnly(t *testing.T) {
	w := newWorld(t)
	w.putFile(w.bobPrivate, w.bob, "files/contract.pdf", pdfOf("Bob signs here"))
	got := w.ok(w.bobConv, "read_doc", map[string]any{"space_id": w.bobPrivate, "path": "files/contract.pdf"})
	if got["content"] != "## Page 1\nBob signs here\n\n" || got["format"] != "pdf" {
		t.Fatalf("pdf: %v", got)
	}
	out := w.status(http.StatusNotFound, w.aliceConv, "read_doc", map[string]any{"space_id": w.bobPrivate, "path": "files/contract.pdf"})
	if strings.Contains(fmt.Sprint(out), "signs") {
		t.Fatalf("leak: %v", out)
	}
	w.putFile(w.alicePrivate, w.alice, "scan.pdf", pdfOf(""))
	if got := w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "scan.pdf"}); !strings.Contains(got["content"].(string), "No text found") {
		t.Fatalf("scan: %v", got)
	}
	w.putFile(w.alicePrivate, w.alice, "locked.pdf", []byte(strings.Replace(string(pdfOf("secret")), "/Root 1 0 R", "/Root 1 0 R /Encrypt 1 0 R", 1)))
	if out := w.status(http.StatusBadRequest, w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "locked.pdf"}); !strings.Contains(fmt.Sprint(out["error"]), "encrypted") {
		t.Fatalf("encrypted: %v", out)
	}
	w.putFile(w.alicePrivate, w.alice, "junk.pdf", []byte("this is not a pdf"))
	w.status(http.StatusBadRequest, w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "junk.pdf"})
}
