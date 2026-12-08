package doctext

import (
	"encoding/binary"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

const maxCMapEntries = 1 << 17

type pdfFont struct {
	wide bool
	uni  map[rune]string
	enc  [256]rune
}

func (d *pdfDoc) loadFont(fd pdfDict) *pdfFont {
	f := &pdfFont{wide: d.res(fd["Subtype"]) == pdfName("Type0")}
	if st, ok := d.res(fd["ToUnicode"]).(*pdfStream); ok {
		if data, err := d.decode(st); err == nil || len(data) > 0 {
			f.uni = parseCMap(data)
		}
	}
	if f.wide {
		return f
	}
	cm := charmap.Windows1252
	enc := d.res(fd["Encoding"])
	base := enc
	diffs := []any(nil)
	if ed, ok := enc.(pdfDict); ok {
		base = d.res(ed["BaseEncoding"])
		diffs, _ = d.res(ed["Differences"]).([]any)
	}
	if base == pdfName("MacRomanEncoding") {
		cm = charmap.Macintosh
	}
	for c := 0; c < 256; c++ {
		if r := cm.DecodeByte(byte(c)); r >= 0x20 && r != utf8.RuneError {
			f.enc[c] = r
		}
	}
	code := 0
	for _, e := range diffs {
		switch v := d.res(e).(type) {
		case int:
			code = v
		case pdfName:
			if code >= 0 && code < 256 {
				f.enc[code] = glyphRune(string(v))
			}
			code++
		}
	}
	return f
}

func (f *pdfFont) decode(s []byte) string {
	var b strings.Builder
	if f.wide {
		for i := 0; i+1 < len(s); i += 2 {
			b.WriteString(f.uni[rune(s[i])<<8|rune(s[i+1])])
		}
		return b.String()
	}
	for _, c := range s {
		if u, ok := f.uni[rune(c)]; ok {
			b.WriteString(u)
		} else if r := f.enc[c]; r != 0 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func parseCMap(data []byte) map[rune]string {
	m := map[rune]string{}
	l := &lexer{b: data}
	var args []any
	for len(m) < maxCMapEntries {
		o, err := l.object(0)
		if err != nil {
			if l.i >= len(l.b) {
				break
			}
			continue
		}
		op, isOp := o.(pdfOp)
		if !isOp {
			args = append(args, o)
			if len(args) > maxPDFElements {
				args = args[:0]
			}
			continue
		}
		switch op {
		case "beginbfchar", "beginbfrange":
			args = args[:0]
		case "endbfchar":
			for i := 0; i+1 < len(args); i += 2 {
				src, ok1 := args[i].(pdfString)
				dst, ok2 := args[i+1].(pdfString)
				if ok1 && ok2 {
					m[beRune(src)] = utf16String(dst, 0)
				}
			}
			args = args[:0]
		case "endbfrange":
			for i := 0; i+2 < len(args); i += 3 {
				lo, ok1 := args[i].(pdfString)
				hi, ok2 := args[i+1].(pdfString)
				if !ok1 || !ok2 || len(lo) > 4 || len(hi) > 4 {
					continue
				}
				from, to := beRune(lo), beRune(hi)
				if from < 0 || to < from || to-from > 0xFFFF {
					continue
				}
				switch dst := args[i+2].(type) {
				case pdfString:
					for c := from; c <= to && len(m) < maxCMapEntries; c++ {
						m[c] = utf16String(dst, c-from)
					}
				case []any:
					for k, e := range dst {
						if s, ok := e.(pdfString); ok && from+rune(k) <= to && len(m) < maxCMapEntries {
							m[from+rune(k)] = utf16String(s, 0)
						}
					}
				}
			}
			args = args[:0]
		}
	}
	return m
}

func beRune(b []byte) rune {
	var v rune
	for _, c := range b {
		v = v<<8 | rune(c)
	}
	return v
}

func utf16String(b []byte, add rune) string {
	if len(b) == 1 {
		return string(rune(b[0]) + add)
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		units = append(units, binary.BigEndian.Uint16(b[i:]))
	}
	runes := utf16.Decode(units)
	if len(runes) > 0 {
		runes[len(runes)-1] += add
	}
	return string(runes)
}

var glyphNames = map[string]rune{
	"space": ' ', "hyphen": '-', "period": '.', "comma": ',', "colon": ':', "semicolon": ';', "exclam": '!', "question": '?',
	"quotesingle": '\'', "quotedbl": '"', "quoteleft": '‘', "quoteright": '’', "quotedblleft": '“', "quotedblright": '”',
	"quotesinglbase": '‚', "quotedblbase": '„', "guillemotleft": '«', "guillemotright": '»', "endash": '–', "emdash": '—',
	"bullet": '•', "ellipsis": '…', "fi": 'ﬁ', "fl": 'ﬂ', "ff": 'ﬀ', "ffi": 'ﬃ', "ffl": 'ﬄ', "parenleft": '(', "parenright": ')',
	"bracketleft": '[', "bracketright": ']', "braceleft": '{', "braceright": '}', "slash": '/', "backslash": '\\',
	"underscore": '_', "plus": '+', "minus": '−', "equal": '=', "less": '<', "greater": '>', "asterisk": '*', "ampersand": '&',
	"percent": '%', "dollar": '$', "numbersign": '#', "at": '@', "asciitilde": '~', "asciicircum": '^', "bar": '|', "grave": '`',
	"copyright": '©', "registered": '®', "trademark": '™', "degree": '°', "plusminus": '±', "multiply": '×', "divide": '÷',
	"section": '§', "paragraph": '¶', "Euro": '€', "sterling": '£', "yen": '¥', "cent": '¢', "periodcentered": '·',
	"germandbls": 'ß', "ae": 'æ', "AE": 'Æ', "oe": 'œ', "OE": 'Œ', "oslash": 'ø', "Oslash": 'Ø', "dotlessi": 'ı', "nbspace": ' ',
	"zero": '0', "one": '1', "two": '2', "three": '3', "four": '4', "five": '5', "six": '6', "seven": '7', "eight": '8', "nine": '9',
}

var accents = map[string]rune{
	"acute": '́', "grave": '̀', "circumflex": '̂', "dieresis": '̈', "tilde": '̃',
	"ring": '̊', "cedilla": '̧', "caron": '̌', "macron": '̄', "breve": '̆', "ogonek": '̨',
}

func glyphRune(name string) rune {
	if r, ok := glyphNames[name]; ok {
		return r
	}
	if len(name) == 1 {
		return rune(name[0])
	}
	if hexName, ok := strings.CutPrefix(name, "uni"); ok && len(hexName) >= 4 {
		return hexRune(hexName[:4])
	}
	if hexName, ok := strings.CutPrefix(name, "u"); ok && len(hexName) >= 4 && len(hexName) <= 6 {
		return hexRune(hexName)
	}
	if len(name) > 1 && (name[0] >= 'A' && name[0] <= 'Z' || name[0] >= 'a' && name[0] <= 'z') {
		if mark, ok := accents[name[1:]]; ok {
			composed := norm.NFC.String(string(rune(name[0])) + string(mark))
			if r, size := utf8.DecodeRuneInString(composed); size == len(composed) {
				return r
			}
		}
	}
	return 0
}

func hexRune(hex string) rune {
	text, err := strconv.Unquote(`"\U` + strings.Repeat("0", 8-len(hex)) + hex + `"`)
	if err != nil {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(text)
	return r
}
