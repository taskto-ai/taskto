package doctext

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
)

const (
	maxSharedBytes = 16 << 20
	maxSheets      = 4096
)

type sheetRef struct{ name, target string }

func readXlsx(a *archive, s *sink, lim Limits) error {
	sheets, sharedPath, err := workbookSheets(a)
	if err != nil {
		return s.finish(err)
	}
	if len(sheets) == 0 {
		return fmt.Errorf("%w: the workbook has no sheets", ErrCorrupt)
	}
	shared := &sharedStrings{}
	if sharedPath != "" && a.has(sharedPath) {
		if err := s.finish(shared.load(a, sharedPath, lim)); err != nil {
			return err
		}
	}
	for _, sh := range sheets {
		if s.full {
			break
		}
		if err := a.b.ctx.Err(); err != nil {
			return err
		}
		if a.b.left <= 0 {
			s.note("the size limit for reading this file")
			break
		}
		s.reached = fmt.Sprintf("sheet %q", sh.name)
		if !s.add("## Sheet: " + sh.name + "\n") {
			break
		}
		if !a.has(sh.target) {
			s.note(fmt.Sprintf("sheet %q is missing from the file", sh.name))
			continue
		}
		if err := s.finish(readSheet(a, sh, shared, s, lim)); err != nil {
			return err
		}
	}
	if shared.missed {
		s.note("some shared text was over the limit and is left out")
	} else if shared.absent {
		s.note("some shared text is missing from the file")
	}
	return nil
}

func workbookSheets(a *archive) ([]sheetRef, string, error) {
	rels, err := a.relationships("xl/_rels/workbook.xml.rels")
	if err != nil {
		return nil, "", err
	}
	sharedPath := "xl/sharedStrings.xml"
	firstID := ""
	for id, r := range rels {
		if strings.HasSuffix(r.kind, "/sharedStrings") && (firstID == "" || id < firstID) {
			firstID, sharedPath = id, r.target
		}
	}
	var sheets []sheetRef
	err = a.walk("xl/workbook.xml", func(_ *walker, t xml.Token) (bool, error) {
		if se, ok := t.(xml.StartElement); ok && se.Name.Local == "sheet" {
			if r, ok := rels[relAttr(se, "id")]; ok && len(sheets) < maxSheets {
				sheets = append(sheets, sheetRef{name: clampName(attr(se, "name")), target: r.target})
			}
		}
		return true, nil
	})
	return sheets, sharedPath, err
}

type sharedStrings struct {
	items  []string
	missed bool
	absent bool
}

func (ss *sharedStrings) load(a *archive, name string, lim Limits) error {
	total := 0
	return a.walk(name, func(w *walker, t xml.Token) (bool, error) {
		se, ok := t.(xml.StartElement)
		if !ok || se.Name.Local != "si" {
			return true, nil
		}
		text, err := siText(w)
		if err != nil {
			return false, err
		}
		if len(ss.items) >= lim.MaxSharedString || total+len(text) > maxSharedBytes {
			ss.missed = true
			return false, nil
		}
		total += len(text)
		ss.items = append(ss.items, text)
		return true, nil
	})
}

func (ss *sharedStrings) get(i int) string {
	if i < 0 || i >= len(ss.items) {
		ss.absent = true
		return ""
	}
	return ss.items[i]
}

func siText(w *walker) (string, error) {
	target := w.depth - 1
	var b strings.Builder
	for w.depth > target {
		t, err := w.next()
		if err != nil {
			return "", err
		}
		if se, ok := t.(xml.StartElement); ok {
			switch se.Name.Local {
			case "rPh":
				if err := w.skip(); err != nil {
					return "", err
				}
			case "t":
				text, err := w.text(maxCellText)
				if err != nil {
					return "", err
				}
				b.WriteString(text)
			}
		}
	}
	return b.String(), nil
}

func columnIndex(ref string) int {
	n := 0
	i := 0
	for ; i < len(ref); i++ {
		c := ref[i]
		switch {
		case c >= 'A' && c <= 'Z':
			n = n*26 + int(c-'A') + 1
		case c >= 'a' && c <= 'z':
			n = n*26 + int(c-'a') + 1
		default:
			if i == 0 {
				return -1
			}
			return n - 1
		}
		if n > 1<<20 {
			return 1 << 20
		}
	}
	return n - 1
}

type sheetReader struct {
	sh        sheetRef
	shared    *sharedStrings
	s         *sink
	lim       Limits
	cells     []string
	rowNumber int
	nextCol   int
	last      int
	wide      bool
}

func readSheet(a *archive, sh sheetRef, shared *sharedStrings, s *sink, lim Limits) error {
	r := &sheetReader{sh: sh, shared: shared, s: s, lim: lim}
	err := a.walk(sh.target, func(w *walker, t xml.Token) (bool, error) {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				return r.startRow(t), nil
			case "c":
				return true, r.cell(w, t)
			}
		case xml.EndElement:
			if t.Name.Local == "row" {
				return r.endRow(), nil
			}
		}
		return true, nil
	})
	if r.wide {
		s.note(fmt.Sprintf("sheet %q has more than %d columns, and the rest are left out", sh.name, lim.MaxColumns))
	}
	return err
}

func (r *sheetReader) startRow(se xml.StartElement) bool {
	r.rowNumber++
	if n, err := strconv.Atoi(attr(se, "r")); err == nil && n > 0 {
		r.rowNumber = n
	}
	if r.rowNumber > r.lim.MaxRows {
		r.s.note(fmt.Sprintf("sheet %q is cut before row %d, as at most %d rows are read", r.sh.name, r.rowNumber, r.lim.MaxRows))
		return false
	}
	r.cells = r.cells[:0]
	r.nextCol = 0
	r.last = -1
	return true
}

func (r *sheetReader) set(col int, text string) {
	if col >= r.lim.MaxColumns {
		r.wide = true
		return
	}
	for len(r.cells) <= col {
		r.cells = append(r.cells, "")
	}
	r.cells[col] = text
	if text != "" {
		r.last = max(r.last, col)
	}
}

func (r *sheetReader) cell(w *walker, se xml.StartElement) error {
	col := columnIndex(attr(se, "r"))
	if col < 0 {
		col = r.nextCol
	}
	r.nextCol = col + 1
	kind := attr(se, "t")
	var value string
	target := w.depth - 1
	for w.depth > target {
		t, err := w.next()
		if err != nil {
			return err
		}
		inner, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		switch inner.Name.Local {
		case "v":
			if value, err = w.text(maxCellText); err != nil {
				return err
			}
		case "is":
			if value, err = siText(w); err != nil {
				return err
			}
		}
	}
	r.set(col, r.render(kind, value))
	return nil
}

func (r *sheetReader) render(kind, value string) string {
	switch kind {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return ""
		}
		return cleanCell(r.shared.get(i))
	case "b":
		if strings.TrimSpace(value) == "1" {
			return "TRUE"
		}
		return "FALSE"
	}
	return cleanCell(strings.TrimSpace(value))
}

func (r *sheetReader) endRow() bool {
	if r.last < 0 {
		return true
	}
	r.s.reached = fmt.Sprintf("sheet %q row %d", r.sh.name, r.rowNumber)
	return r.s.add(strings.Join(r.cells[:r.last+1], "\t") + "\n")
}
