package doctext

import (
	"bytes"
	"errors"
	"strconv"
)

type (
	pdfName   string
	pdfRef    int
	pdfOp     string
	pdfString []byte
	pdfDict   map[string]any
	pdfStream struct {
		dict pdfDict
		raw  []byte
	}
)

var errPDFSyntax = errors.New("doctext: pdf syntax")

const (
	maxPDFDepth    = 32
	maxPDFElements = 1 << 16
)

type lexer struct {
	b []byte
	i int
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}

func isDelimiter(c byte) bool {
	return bytes.IndexByte([]byte("()<>[]{}/%"), c) >= 0
}

func (l *lexer) skipSpace() {
	for l.i < len(l.b) {
		c := l.b[l.i]
		switch {
		case isSpace(c):
			l.i++
		case c == '%':
			for l.i < len(l.b) && l.b[l.i] != '\n' && l.b[l.i] != '\r' {
				l.i++
			}
		default:
			return
		}
	}
}

func (l *lexer) word() string {
	start := l.i
	for l.i < len(l.b) && !isSpace(l.b[l.i]) && !isDelimiter(l.b[l.i]) {
		l.i++
	}
	return string(l.b[start:l.i])
}

func (l *lexer) object(depth int) (any, error) {
	if depth > maxPDFDepth {
		return nil, errPDFSyntax
	}
	l.skipSpace()
	if l.i >= len(l.b) {
		return nil, errPDFSyntax
	}
	switch c := l.b[l.i]; {
	case c == '/':
		l.i++
		return pdfName(unescapeName(l.word())), nil
	case c == '(':
		return l.literal()
	case c == '<' && l.i+1 < len(l.b) && l.b[l.i+1] == '<':
		l.i += 2
		return l.dict(depth)
	case c == '<':
		return l.hex()
	case c == '[':
		l.i++
		return l.array(depth)
	case c == ']' || c == '>' || c == ')' || c == '{' || c == '}':
		l.i++
		return pdfOp(string(c)), nil
	}
	w := l.word()
	if w == "" {
		l.i++
		return nil, errPDFSyntax
	}
	if n, err := strconv.ParseInt(w, 10, 64); err == nil {
		if n >= 0 {
			if _, ok := l.reference(); ok {
				return pdfRef(n), nil
			}
		}
		return int(n), nil
	}
	if f, err := strconv.ParseFloat(w, 64); err == nil {
		return f, nil
	}
	switch w {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	}
	return pdfOp(w), nil
}

func (l *lexer) reference() (int, bool) {
	save := l.i
	l.skipSpace()
	w := l.word()
	if g, err := strconv.ParseUint(w, 10, 32); err == nil {
		l.skipSpace()
		if l.i < len(l.b) && l.b[l.i] == 'R' && (l.i+1 == len(l.b) || isSpace(l.b[l.i+1]) || isDelimiter(l.b[l.i+1])) {
			l.i++
			return int(g), true
		}
	}
	l.i = save
	return 0, false
}

func unescapeName(s string) string {
	if !bytes.Contains([]byte(s), []byte{'#'}) {
		return s
	}
	var out []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				out = append(out, byte(v))
				i += 2
				continue
			}
		}
		out = append(out, s[i])
	}
	return string(out)
}

func (l *lexer) literal() (any, error) {
	l.i++
	var out []byte
	depth := 1
	for l.i < len(l.b) {
		c := l.b[l.i]
		l.i++
		switch c {
		case '(':
			depth++
			out = append(out, c)
		case ')':
			depth--
			if depth == 0 {
				return pdfString(out), nil
			}
			out = append(out, c)
		case '\\':
			if l.i >= len(l.b) {
				return nil, errPDFSyntax
			}
			e := l.b[l.i]
			l.i++
			switch {
			case e == 'n':
				out = append(out, '\n')
			case e == 'r':
				out = append(out, '\r')
			case e == 't':
				out = append(out, '\t')
			case e == 'b':
				out = append(out, '\b')
			case e == 'f':
				out = append(out, '\f')
			case e >= '0' && e <= '7':
				v := e - '0'
				for k := 0; k < 2 && l.i < len(l.b) && l.b[l.i] >= '0' && l.b[l.i] <= '7'; k++ {
					v = v*8 + (l.b[l.i] - '0')
					l.i++
				}
				out = append(out, v)
			case e == '\r':
				if l.i < len(l.b) && l.b[l.i] == '\n' {
					l.i++
				}
			case e == '\n':
			default:
				out = append(out, e)
			}
		default:
			out = append(out, c)
		}
	}
	return nil, errPDFSyntax
}

func (l *lexer) hex() (any, error) {
	l.i++
	var out []byte
	var half byte
	have := false
	for l.i < len(l.b) {
		c := l.b[l.i]
		l.i++
		if c == '>' {
			if have {
				out = append(out, half<<4)
			}
			return pdfString(out), nil
		}
		v, ok := hexDigit(c)
		if !ok {
			continue
		}
		if !have {
			half, have = v, true
		} else {
			out = append(out, half<<4|v)
			have = false
		}
	}
	return nil, errPDFSyntax
}

func (l *lexer) array(depth int) (any, error) {
	var out []any
	for {
		o, err := l.object(depth + 1)
		if err != nil {
			return nil, err
		}
		if op, ok := o.(pdfOp); ok {
			if op == "]" {
				return out, nil
			}
			continue
		}
		if len(out) >= maxPDFElements {
			return nil, errPDFSyntax
		}
		out = append(out, o)
	}
}

func (l *lexer) dict(depth int) (any, error) {
	d := pdfDict{}
	for {
		k, err := l.object(depth + 1)
		if err != nil {
			return nil, err
		}
		if op, ok := k.(pdfOp); ok {
			if op == ">" {
				if l.i < len(l.b) && l.b[l.i] == '>' {
					l.i++
				}
				return d, nil
			}
			continue
		}
		key, ok := k.(pdfName)
		if !ok {
			continue
		}
		v, err := l.object(depth + 1)
		if err != nil {
			return nil, err
		}
		if op, ok := v.(pdfOp); ok && op == ">" {
			if l.i < len(l.b) && l.b[l.i] == '>' {
				l.i++
			}
			return d, nil
		}
		if len(d) >= maxPDFElements {
			return nil, errPDFSyntax
		}
		d[string(key)] = v
	}
}

func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
