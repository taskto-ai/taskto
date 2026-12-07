package doctext

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
)

const (
	maxPDFFile    = 64 << 20
	maxXrefChain  = 64
	maxResolve    = 16
	maxObjectGets = 1 << 20
)

type xrefEntry struct {
	offset int
}

type pdfDoc struct {
	ctx     context.Context
	b       []byte
	xref    map[int]xrefEntry
	trailer pdfDict
	cache   map[int]any
	left    int64
	part    int64
	gets    int
	hit     bool
}

func newPDF(ctx context.Context, b []byte, lim Limits) *pdfDoc {
	return &pdfDoc{ctx: ctx, b: b, xref: map[int]xrefEntry{}, cache: map[int]any{}, left: 2 * lim.MaxTotalBytes, part: lim.MaxPartBytes}
}

func (d *pdfDoc) open() error {
	err := d.loadXref()
	if err == nil {
		err = d.checkRoot()
	}
	if err != nil {
		if d.ctx.Err() != nil {
			return d.ctx.Err()
		}
		return fmt.Errorf("%w: it is not a PDF file, or its structure is damaged", ErrCorrupt)
	}
	if d.trailer["Encrypt"] != nil {
		return fmt.Errorf("%w: it is encrypted (password protected)", ErrCorrupt)
	}
	return nil
}

func (d *pdfDoc) checkRoot() error {
	root, ok := d.res(d.trailer["Root"]).(pdfDict)
	if !ok {
		return errPDFSyntax
	}
	if _, ok := d.res(root["Pages"]).(pdfDict); !ok {
		return errPDFSyntax
	}
	return nil
}

func (d *pdfDoc) loadXref() error {
	tail := d.b[max(0, len(d.b)-1024):]
	i := bytes.LastIndex(tail, []byte("startxref"))
	if i < 0 {
		return errPDFSyntax
	}
	l := &lexer{b: tail, i: i + len("startxref")}
	o, err := l.object(0)
	off, ok := o.(int)
	if err != nil || !ok {
		return errPDFSyntax
	}
	seen := map[int]bool{}
	for n := 0; n < maxXrefChain && off > 0 && off < len(d.b) && !seen[off]; n++ {
		seen[off] = true
		tr, err := d.section(off)
		if err != nil {
			return err
		}
		if d.trailer == nil {
			d.trailer = tr
		} else {
			for k, v := range tr {
				if _, has := d.trailer[k]; !has {
					d.trailer[k] = v
				}
			}
		}
		if hybrid, ok := tr["XRefStm"].(int); ok && hybrid > 0 && hybrid < len(d.b) && !seen[hybrid] {
			seen[hybrid] = true
			if _, err := d.section(hybrid); err != nil {
				return err
			}
		}
		off, _ = tr["Prev"].(int)
	}
	if d.trailer == nil {
		return errPDFSyntax
	}
	return nil
}

func (d *pdfDoc) section(off int) (pdfDict, error) {
	l := &lexer{b: d.b, i: off}
	l.skipSpace()
	if bytes.HasPrefix(d.b[l.i:], []byte("xref")) {
		l.i += 4
		return d.table(l)
	}
	return nil, errPDFSyntax
}

func (d *pdfDoc) table(l *lexer) (pdfDict, error) {
	for {
		l.skipSpace()
		save := l.i
		o, err := l.object(0)
		if err != nil {
			return nil, err
		}
		if op, ok := o.(pdfOp); ok && op == "trailer" {
			t, err := l.object(0)
			tr, ok := t.(pdfDict)
			if err != nil || !ok {
				return nil, errPDFSyntax
			}
			return tr, nil
		}
		first, ok1 := o.(int)
		c, err := l.object(0)
		count, ok2 := c.(int)
		if err != nil || !ok1 || !ok2 || count < 0 || count > len(d.b)/16 {
			l.i = save
			return nil, errPDFSyntax
		}
		for k := 0; k < count; k++ {
			off, e1 := l.object(0)
			_, e2 := l.object(0)
			kind, e3 := l.object(0)
			offset, ok := off.(int)
			if e1 != nil || e2 != nil || e3 != nil || !ok {
				return nil, errPDFSyntax
			}
			if kind == pdfOp("n") {
				if _, has := d.xref[first+k]; !has {
					d.xref[first+k] = xrefEntry{offset: offset}
				}
			}
		}
	}
}

func (d *pdfDoc) get(n int) any {
	if o, ok := d.cache[n]; ok {
		return o
	}
	d.gets++
	if d.gets > maxObjectGets {
		return nil
	}
	e, ok := d.xref[n]
	if !ok {
		return nil
	}
	o, err := d.indirectAt(e.offset, n)
	if err != nil {
		o = nil
	}
	d.cache[n] = o
	return o
}

func (d *pdfDoc) res(o any) any {
	for i := 0; i < maxResolve; i++ {
		r, ok := o.(pdfRef)
		if !ok {
			return o
		}
		o = d.get(int(r))
	}
	return nil
}

func (d *pdfDoc) indirectAt(off, want int) (any, error) {
	if off < 0 || off >= len(d.b) {
		return nil, errPDFSyntax
	}
	l := &lexer{b: d.b, i: off}
	n, e1 := l.object(0)
	_, e2 := l.object(0)
	kw, e3 := l.object(0)
	num, ok := n.(int)
	if e1 != nil || e2 != nil || e3 != nil || !ok || kw != pdfOp("obj") || (want >= 0 && num != want) {
		return nil, errPDFSyntax
	}
	o, err := l.object(0)
	if err != nil {
		return nil, err
	}
	dict, isDict := o.(pdfDict)
	if !isDict {
		return o, nil
	}
	l.skipSpace()
	if !bytes.HasPrefix(d.b[l.i:], []byte("stream")) {
		return dict, nil
	}
	start := l.i + len("stream")
	if start < len(d.b) && d.b[start] == '\r' {
		start++
	}
	if start < len(d.b) && d.b[start] == '\n' {
		start++
	}
	end := -1
	if length, ok := d.res(dict["Length"]).(int); ok && length >= 0 && start+length <= len(d.b) {
		rest := &lexer{b: d.b, i: start + length}
		rest.skipSpace()
		if bytes.HasPrefix(d.b[rest.i:], []byte("endstream")) {
			end = start + length
		}
	}
	if end < 0 {
		i := bytes.Index(d.b[start:], []byte("endstream"))
		if i < 0 {
			return nil, errPDFSyntax
		}
		end = start + i
		for end > start && (d.b[end-1] == '\n' || d.b[end-1] == '\r') {
			end--
		}
	}
	return &pdfStream{dict: dict, raw: d.b[start:end]}, nil
}

var errPDFBudget = errors.New("doctext: pdf read limit")

func (d *pdfDoc) decode(st *pdfStream) ([]byte, error) {
	data := st.raw
	d.left -= int64(len(data))
	if d.left < 0 {
		d.hit = true
		return nil, errPDFBudget
	}
	filters, _ := d.filterList(st.dict)
	for _, f := range filters {
		if err := d.ctx.Err(); err != nil {
			return nil, err
		}
		var err error
		switch f {
		case "FlateDecode", "Fl":
			data, err = d.inflate(data)
		default:
			return nil, fmt.Errorf("%w: the filter %s is not supported", errPDFSyntax, f)
		}
		if errors.Is(err, errPDFBudget) {
			d.hit = true
		}
		if err != nil && len(data) == 0 {
			return nil, err
		}
	}
	return data, nil
}

func (d *pdfDoc) filterList(dict pdfDict) ([]string, []any) {
	var names []string
	var params []any
	f := d.res(dict["Filter"])
	if f == nil {
		f = d.res(dict["F"])
	}
	p := d.res(dict["DecodeParms"])
	if p == nil {
		p = d.res(dict["DP"])
	}
	switch v := f.(type) {
	case pdfName:
		names = []string{string(v)}
		params = []any{d.res(p)}
	case []any:
		pa, _ := p.([]any)
		for i, e := range v {
			if n, ok := d.res(e).(pdfName); ok {
				names = append(names, string(n))
				var pp any
				if i < len(pa) {
					pp = d.res(pa[i])
				}
				params = append(params, pp)
			}
		}
	}
	return names, params
}

func (d *pdfDoc) inflate(raw []byte) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	buf := make([]byte, 32<<10)
	var total int64
	for {
		if err := d.ctx.Err(); err != nil {
			return nil, err
		}
		n, err := zr.Read(buf)
		total += int64(n)
		d.left -= int64(n)
		if total > d.part || d.left < 0 {
			return out.Bytes(), errPDFBudget
		}
		out.Write(buf[:n])
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out.Bytes(), nil
			}
			return out.Bytes(), err
		}
	}
}
