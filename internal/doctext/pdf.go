package doctext

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/ascii85"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
)

const (
	maxPDFFile    = 64 << 20
	maxXrefChain  = 64
	maxResolve    = 16
	maxObjectGets = 1 << 20
	maxRebuilt    = 1 << 18
)

type xrefEntry struct {
	offset int
	stm    int
	index  int
}

type pdfDoc struct {
	ctx     context.Context
	b       []byte
	xref    map[int]xrefEntry
	trailer pdfDict
	cache   map[int]any
	stms    map[int]map[int]any
	left    int64
	part    int64
	gets    int
	hit     bool
	scan    int64
}

func newPDF(ctx context.Context, b []byte, lim Limits) *pdfDoc {
	return &pdfDoc{ctx: ctx, b: b, xref: map[int]xrefEntry{}, cache: map[int]any{}, stms: map[int]map[int]any{}, left: 2 * lim.MaxTotalBytes, part: lim.MaxPartBytes, scan: 8*int64(len(b)) + 1<<20}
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
		d.xref, d.trailer, d.cache, d.stms = map[int]xrefEntry{}, nil, map[int]any{}, map[int]map[int]any{}
		if err := d.rebuild(); err != nil {
			return fmt.Errorf("%w: it is not a PDF file, or its structure is damaged", ErrCorrupt)
		}
		if err := d.checkRoot(); err != nil {
			return fmt.Errorf("%w: it is not a PDF file, or its structure is damaged", ErrCorrupt)
		}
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
	obj, err := d.indirectAt(off, -1)
	if err != nil {
		return nil, err
	}
	st, ok := obj.(*pdfStream)
	if !ok || st.dict["Type"] != pdfName("XRef") {
		return nil, errPDFSyntax
	}
	return st.dict, d.xrefStream(st)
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

func (d *pdfDoc) xrefStream(st *pdfStream) error {
	data, err := d.decode(st)
	if err != nil {
		return err
	}
	w, ok := st.dict["W"].([]any)
	if !ok || len(w) != 3 {
		return errPDFSyntax
	}
	var width [3]int
	for i := range width {
		n, ok := w[i].(int)
		if !ok || n < 0 || n > 4 {
			return errPDFSyntax
		}
		width[i] = n
	}
	rec := width[0] + width[1] + width[2]
	if rec == 0 {
		return errPDFSyntax
	}
	index, _ := st.dict["Index"].([]any)
	if index == nil {
		size, _ := st.dict["Size"].(int)
		index = []any{0, size}
	}
	pos := 0
	for k := 0; k+1 < len(index); k += 2 {
		first, ok1 := index[k].(int)
		count, ok2 := index[k+1].(int)
		if !ok1 || !ok2 || count < 0 {
			return errPDFSyntax
		}
		for n := 0; n < count && pos+rec <= len(data); n++ {
			kind := 1
			if width[0] > 0 {
				kind = beInt(data[pos : pos+width[0]])
			}
			a := beInt(data[pos+width[0] : pos+width[0]+width[1]])
			b := beInt(data[pos+width[0]+width[1] : pos+rec])
			pos += rec
			if _, has := d.xref[first+n]; has {
				continue
			}
			switch kind {
			case 1:
				d.xref[first+n] = xrefEntry{offset: a}
			case 2:
				d.xref[first+n] = xrefEntry{stm: a, index: b}
			}
		}
	}
	return nil
}

func beInt(b []byte) int {
	v := 0
	for _, c := range b {
		v = v<<8 | int(c)
	}
	return v
}

func (d *pdfDoc) rebuild() error {
	b := d.b
	for from := 0; ; {
		i := bytes.Index(b[from:], []byte("obj"))
		if i < 0 {
			break
		}
		at := from + i
		from = at + 3
		if at > 0 && !isSpace(b[at-1]) && (b[at-1] < '0' || b[at-1] > '9') {
			continue
		}
		j := at
		for j > 0 && isSpace(b[j-1]) {
			j--
		}
		g := j
		for g > 0 && b[g-1] >= '0' && b[g-1] <= '9' {
			g--
		}
		k := g
		for k > 0 && isSpace(b[k-1]) {
			k--
		}
		n := k
		for n > 0 && b[n-1] >= '0' && b[n-1] <= '9' {
			n--
		}
		if g == j || n == k || k == g || k-n > 9 {
			continue
		}
		num, _ := strconv.Atoi(string(b[n:k]))
		if _, has := d.xref[num]; !has && len(d.xref) >= maxRebuilt {
			break
		}
		d.xref[num] = xrefEntry{offset: n}
	}
	for from := 0; ; {
		i := bytes.Index(b[from:], []byte("trailer"))
		if i < 0 {
			break
		}
		from += i + 7
		l := &lexer{b: b, i: from}
		if t, err := l.object(0); err == nil {
			if tr, ok := t.(pdfDict); ok && tr["Root"] != nil {
				d.trailer = tr
			}
		}
	}
	nums := make([]int, 0, len(d.xref))
	for n := range d.xref {
		nums = append(nums, n)
	}
	for _, n := range nums {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		switch o := d.get(n).(type) {
		case *pdfStream:
			switch o.dict["Type"] {
			case pdfName("ObjStm"):
				d.registerObjStm(n)
			case pdfName("XRef"):
				if d.trailer == nil && o.dict["Root"] != nil {
					d.trailer = o.dict
				}
			}
		case pdfDict:
			if o["Type"] == pdfName("Catalog") && d.trailer == nil {
				d.trailer = pdfDict{"Root": pdfRef(n)}
			}
		}
	}
	if d.trailer == nil {
		return errPDFSyntax
	}
	return nil
}

func (d *pdfDoc) registerObjStm(n int) {
	objs := d.objStm(n)
	for inner := range objs {
		if _, has := d.xref[inner]; !has {
			d.xref[inner] = xrefEntry{stm: n, index: -1}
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
	var o any
	if e.stm != 0 {
		o = d.objStm(e.stm)[n]
	} else {
		var err error
		if o, err = d.indirectAt(e.offset, n); err != nil {
			o = nil
		}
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
		if d.scan <= 0 {
			return nil, errPDFSyntax
		}
		i := bytes.Index(d.b[start:], []byte("endstream"))
		d.scan -= int64(len(d.b) - start)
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

func (d *pdfDoc) objStm(n int) map[int]any {
	if m, ok := d.stms[n]; ok {
		return m
	}
	m := map[int]any{}
	d.stms[n] = m
	st, ok := d.get(n).(*pdfStream)
	if !ok {
		return m
	}
	data, err := d.decode(st)
	if err != nil && len(data) == 0 {
		return m
	}
	count, _ := d.res(st.dict["N"]).(int)
	first, _ := d.res(st.dict["First"]).(int)
	if count <= 0 || count > len(data)/2 || first < 0 || first > len(data) {
		return m
	}
	head := &lexer{b: data[:first]}
	type pair struct{ num, off int }
	pairs := make([]pair, 0, count)
	for k := 0; k < count; k++ {
		a, e1 := head.object(0)
		b, e2 := head.object(0)
		num, ok1 := a.(int)
		off, ok2 := b.(int)
		if e1 != nil || e2 != nil || !ok1 || !ok2 {
			break
		}
		pairs = append(pairs, pair{num, off})
	}
	for _, p := range pairs {
		if first+p.off < 0 || first+p.off >= len(data) {
			continue
		}
		l := &lexer{b: data, i: first + p.off}
		if o, err := l.object(0); err == nil {
			if _, dup := m[p.num]; !dup {
				m[p.num] = o
			}
		}
	}
	return m
}

var errPDFBudget = errors.New("doctext: pdf read limit")

func (d *pdfDoc) decode(st *pdfStream) ([]byte, error) {
	data := st.raw
	d.left -= int64(len(data))
	if d.left < 0 {
		d.hit = true
		return nil, errPDFBudget
	}
	filters, params := d.filterList(st.dict)
	for i, f := range filters {
		if err := d.ctx.Err(); err != nil {
			return nil, err
		}
		var err error
		switch f {
		case "FlateDecode", "Fl":
			data, err = d.inflate(data)
			if len(data) > 0 {
				if p, ok := params[i].(pdfDict); ok {
					data, err = d.unpredict(data, p), nil
				}
			}
		case "ASCIIHexDecode", "AHx":
			data, err = decodeHex(data)
		case "ASCII85Decode", "A85":
			data, err = decode85(data)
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

func decodeHex(b []byte) ([]byte, error) {
	b = bytes.TrimSpace(b)
	clean := make([]byte, 0, len(b))
	for _, c := range b {
		if c == '>' {
			break
		}
		if !isSpace(c) {
			clean = append(clean, c)
		}
	}
	if len(clean)%2 == 1 {
		clean = append(clean, '0')
	}
	out := make([]byte, hex.DecodedLen(len(clean)))
	n, err := hex.Decode(out, clean)
	return out[:n], err
}

func decode85(b []byte) ([]byte, error) {
	clean := make([]byte, 0, len(b))
	for _, c := range bytes.TrimPrefix(bytes.TrimSpace(b), []byte("<~")) {
		if !isSpace(c) {
			clean = append(clean, c)
		}
	}
	clean = bytes.TrimSuffix(clean, []byte("~>"))
	out := make([]byte, 4*len(clean)/5+8)
	n, _, err := ascii85.Decode(out, clean, true)
	return out[:n], err
}

func (d *pdfDoc) unpredict(data []byte, p pdfDict) []byte {
	predictor, _ := d.res(p["Predictor"]).(int)
	if predictor < 10 {
		return data
	}
	colors, ok := d.res(p["Colors"]).(int)
	if !ok || colors < 1 {
		colors = 1
	}
	bpc, ok := d.res(p["BitsPerComponent"]).(int)
	if !ok || bpc < 1 {
		bpc = 8
	}
	columns, ok := d.res(p["Columns"]).(int)
	if !ok || columns < 1 {
		columns = 1
	}
	row := (colors*bpc*columns + 7) / 8
	bpp := max(1, colors*bpc/8)
	if row <= 0 || row > 1<<24 {
		return data
	}
	out := make([]byte, 0, len(data))
	prev := make([]byte, row)
	for pos := 0; pos+1+row <= len(data); pos += 1 + row {
		kind, cur := data[pos], append([]byte(nil), data[pos+1:pos+1+row]...)
		for i := range cur {
			var a, b, c byte
			if i >= bpp {
				a = cur[i-bpp]
				c = prev[i-bpp]
			}
			b = prev[i]
			switch kind {
			case 1:
				cur[i] += a
			case 2:
				cur[i] += b
			case 3:
				cur[i] += (a >> 1) + (b >> 1) + (a & b & 1)
			case 4:
				cur[i] += paeth(a, b, c)
			}
		}
		out = append(out, cur...)
		prev = cur
	}
	return out
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	switch {
	case pa <= pb && pa <= pc:
		return a
	case pb <= pc:
		return b
	}
	return c
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
