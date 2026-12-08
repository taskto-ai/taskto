package doctext

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
)

const (
	maxPDFPages   = 2000
	maxFormDepth  = 3
	maxFormUses   = 200
	maxOperands   = 64
	opsPerCtxPoll = 1024
)

type pdfPage struct {
	dict      pdfDict
	resources pdfDict
}

func readPDF(ctx context.Context, r io.ReaderAt, size int64, s *sink, lim Limits) error {
	if size > maxPDFFile {
		return fmt.Errorf("%w: a PDF over %d MiB is not read", ErrTooLarge, maxPDFFile>>20)
	}
	b := make([]byte, size)
	if _, err := r.ReadAt(b, 0); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if !bytes.Contains(b[:min(len(b), 1024)], []byte("%PDF-")) {
		return fmt.Errorf("%w: it is not a PDF file", ErrCorrupt)
	}
	d := newPDF(ctx, b, lim)
	if err := d.open(); err != nil {
		return err
	}
	pages, more := d.pages()
	fonts := map[int]*pdfFont{}
	found := false
	for i, p := range pages {
		if s.full {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		s.reached = fmt.Sprintf("page %d", i+1)
		t := &pdfText{d: d, fonts: fonts}
		t.page(p)
		text := strings.TrimSpace(t.out.String())
		if text == "" {
			continue
		}
		found = true
		if !s.add("## Page " + fmt.Sprint(i+1) + "\n" + text + "\n\n") {
			break
		}
	}
	if d.hit {
		s.note("the size limit for reading this file")
	}
	if more && !s.full {
		s.note(fmt.Sprintf("a PDF is read up to %d pages", maxPDFPages))
	}
	if !found && !s.truncated {
		s.add("[No text found: the PDF may be scans or pictures of pages.]\n")
	}
	return nil
}

func (d *pdfDoc) pages() ([]pdfPage, bool) {
	root, _ := d.res(d.trailer["Root"]).(pdfDict)
	type node struct {
		o   any
		res pdfDict
	}
	stack := []node{{root["Pages"], nil}}
	seen := map[int]bool{}
	var pages []pdfPage
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if r, ok := n.o.(pdfRef); ok {
			if seen[int(r)] {
				continue
			}
			seen[int(r)] = true
		}
		dict, ok := d.res(n.o).(pdfDict)
		if !ok {
			continue
		}
		res := n.res
		if rd, ok := d.res(dict["Resources"]).(pdfDict); ok {
			res = rd
		}
		kids, isTree := d.res(dict["Kids"]).([]any)
		if !isTree {
			if len(pages) >= maxPDFPages {
				return pages, true
			}
			pages = append(pages, pdfPage{dict: dict, resources: res})
			continue
		}
		for i := len(kids) - 1; i >= 0; i-- {
			stack = append(stack, node{kids[i], res})
		}
		if len(seen) > 4*maxPDFPages+len(d.xref) {
			break
		}
	}
	return pages, false
}

type pdfText struct {
	d       *pdfDoc
	fonts   map[int]*pdfFont
	out     strings.Builder
	font    *pdfFont
	x, y    float64
	lineY   float64
	leading float64
	dirty   bool
	forms   int
	ops     int
}

func (t *pdfText) page(p pdfPage) {
	var content []byte
	switch c := t.d.res(p.dict["Contents"]).(type) {
	case *pdfStream:
		content = t.stream(c)
	case []any:
		for _, e := range c {
			if st, ok := t.d.res(e).(*pdfStream); ok {
				content = append(content, t.stream(st)...)
				content = append(content, '\n')
			}
		}
	}
	t.run(content, p.resources, 0)
}

func (t *pdfText) stream(st *pdfStream) []byte {
	data, _ := t.d.decode(st)
	return data
}

func (t *pdfText) run(content []byte, res pdfDict, depth int) {
	l := &lexer{b: content}
	var args []any
	for {
		o, err := l.object(0)
		if err != nil {
			if l.i >= len(l.b) {
				return
			}
			args = args[:0]
			continue
		}
		op, isOp := o.(pdfOp)
		if !isOp {
			if len(args) >= maxOperands {
				args = args[:0]
			}
			args = append(args, o)
			continue
		}
		t.ops++
		if t.ops%opsPerCtxPoll == 0 && t.d.ctx.Err() != nil {
			return
		}
		if op == "BI" {
			skipInlineImage(l)
		} else {
			t.operator(string(op), args, res, depth)
		}
		args = args[:0]
	}
}

func skipInlineImage(l *lexer) {
	i := bytes.Index(l.b[l.i:], []byte("ID"))
	if i < 0 {
		l.i = len(l.b)
		return
	}
	l.i += i + 2
	for {
		j := bytes.Index(l.b[l.i:], []byte("EI"))
		if j < 0 {
			l.i = len(l.b)
			return
		}
		at := l.i + j
		l.i = at + 2
		if at > 0 && isSpace(l.b[at-1]) && (l.i >= len(l.b) || isSpace(l.b[l.i])) {
			return
		}
	}
}

func (t *pdfText) operator(op string, a []any, res pdfDict, depth int) {
	nums := func(n int) ([]float64, bool) {
		if len(a) < n {
			return nil, false
		}
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			v, ok := number(a[len(a)-n+i])
			if !ok {
				return nil, false
			}
			out[i] = v
		}
		return out, true
	}
	switch op {
	case "BT":
		t.x, t.y = 0, 0
	case "Tf":
		if len(a) >= 1 {
			if name, ok := a[0].(pdfName); ok {
				t.font = t.lookupFont(res, string(name))
			}
		}
	case "TL":
		if v, ok := nums(1); ok {
			t.leading = v[0]
		}
	case "Td":
		if v, ok := nums(2); ok {
			t.at(t.x+v[0], t.y+v[1])
		}
	case "TD":
		if v, ok := nums(2); ok {
			t.leading = -v[1]
			t.at(t.x+v[0], t.y+v[1])
		}
	case "T*":
		t.at(t.x, t.y-t.leading)
	case "Tm":
		if v, ok := nums(6); ok {
			t.at(v[4], v[5])
		}
	case "Tj":
		if len(a) >= 1 {
			t.show(a[len(a)-1])
		}
	case "'":
		t.at(t.x, t.y-t.leading)
		if len(a) >= 1 {
			t.show(a[len(a)-1])
		}
	case "\"":
		t.at(t.x, t.y-t.leading)
		if len(a) >= 3 {
			t.show(a[2])
		}
	case "TJ":
		if len(a) >= 1 {
			t.array(a[len(a)-1])
		}
	case "Do":
		if len(a) >= 1 {
			t.form(a[len(a)-1], res, depth)
		}
	}
}

func (t *pdfText) lookupFont(res pdfDict, name string) *pdfFont {
	fonts, _ := t.d.res(res["Font"]).(pdfDict)
	raw, ok := fonts[name]
	if !ok {
		return nil
	}
	ref, isRef := raw.(pdfRef)
	if isRef {
		if f, ok := t.fonts[int(ref)]; ok {
			return f
		}
	}
	fd, ok := t.d.res(raw).(pdfDict)
	if !ok {
		return nil
	}
	f := t.d.loadFont(fd)
	if isRef {
		t.fonts[int(ref)] = f
	}
	return f
}

func (t *pdfText) at(x, y float64) {
	if t.dirty {
		if math.Abs(y-t.lineY) > 1 {
			t.separate("\n")
		} else if x != t.x {
			t.separate(" ")
		}
	}
	t.dirty = false
	t.x, t.y, t.lineY = x, y, y
}

func (t *pdfText) separate(sep string) {
	s := t.out.String()
	if s == "" || strings.HasSuffix(s, "\n") || (sep == " " && strings.HasSuffix(s, " ")) {
		return
	}
	t.out.WriteString(sep)
}

func (t *pdfText) show(o any) {
	s, ok := o.(pdfString)
	if !ok || t.font == nil {
		return
	}
	if text := t.font.decode(s); text != "" {
		t.out.WriteString(text)
		t.dirty = true
	}
}

func (t *pdfText) array(o any) {
	items, _ := o.([]any)
	for _, it := range items {
		if n, ok := number(it); ok {
			if n <= -200 && t.dirty {
				t.separate(" ")
			}
			continue
		}
		t.show(it)
	}
}

func (t *pdfText) form(o any, res pdfDict, depth int) {
	name, ok := o.(pdfName)
	if !ok || depth >= maxFormDepth || t.forms >= maxFormUses {
		return
	}
	xobjects, _ := t.d.res(res["XObject"]).(pdfDict)
	st, ok := t.d.res(xobjects[string(name)]).(*pdfStream)
	if !ok || t.d.res(st.dict["Subtype"]) != pdfName("Form") {
		return
	}
	t.forms++
	inner := res
	if rd, ok := t.d.res(st.dict["Resources"]).(pdfDict); ok {
		inner = rd
	}
	keep := t.font
	t.run(t.stream(st), inner, depth+1)
	t.font = keep
}
func number(o any) (float64, bool) {
	switch v := o.(type) {
	case int:
		return float64(v), true
	case float64:
		return v, true
	}
	return 0, false
}
