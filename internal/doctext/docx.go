package doctext

import (
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
)

const maxCellText = 1 << 15

func (s *sink) finish(err error) error {
	if errors.Is(err, errBudget) {
		s.note("the size limit for reading this file")
		return nil
	}
	return err
}

type textBlocks struct {
	s          *sink
	para       strings.Builder
	paraDepth  int
	tableDepth int
	cell       []string
	row        []string
	count      int
	track      bool
	skipEmpty  bool
	inRowProps bool
	rowDeleted bool
}

func (b *textBlocks) flush() {
	text := b.para.String()
	if b.paraDepth == 0 || strings.TrimSpace(text) == "" {
		return
	}
	if b.tableDepth > 0 {
		b.s.add(strings.Join(append(b.row, strings.Join(append(b.cell, strings.TrimSpace(text)), " ")), "\t") + "\n")
		return
	}
	b.s.add(text + "\n")
}

func (b *textBlocks) reach() {
	b.count++
	if b.track {
		b.s.reached = fmt.Sprintf("paragraph %d", b.count)
	}
}

func (b *textBlocks) startParagraph() {
	b.paraDepth++
	if b.paraDepth == 1 {
		b.para.Reset()
		return
	}
	b.para.WriteByte(' ')
}

func (b *textBlocks) endParagraph() bool {
	if b.paraDepth == 0 {
		return true
	}
	b.paraDepth--
	if b.paraDepth > 0 {
		return true
	}
	text := b.para.String()
	b.para.Reset()
	if b.tableDepth > 0 {
		if strings.TrimSpace(text) != "" {
			b.cell = append(b.cell, strings.TrimSpace(text))
		}
		return true
	}
	if b.skipEmpty && strings.TrimSpace(text) == "" {
		return true
	}
	b.reach()
	return b.s.add(text + "\n")
}

func (b *textBlocks) startCell() {
	if b.tableDepth == 1 {
		b.cell = b.cell[:0]
	}
}

func (b *textBlocks) endCell() {
	if b.tableDepth == 1 {
		b.row = append(b.row, cleanCell(strings.Join(b.cell, " ")))
	}
}

func (b *textBlocks) endRow() bool {
	if b.tableDepth != 1 {
		return true
	}
	line := strings.Join(b.row, "\t")
	b.row = b.row[:0]
	if b.rowDeleted {
		b.rowDeleted = false
		return true
	}
	b.reach()
	return b.s.add(line + "\n")
}

func (b *textBlocks) write(text string) {
	if b.paraDepth > 0 {
		b.para.WriteString(text)
	}
}

func readDocx(a *archive, s *sink) error {
	b := &textBlocks{s: s, track: true}
	err := a.walk("word/document.xml", func(w *walker, t xml.Token) (bool, error) {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "Fallback", "moveFrom":
				return true, w.skip()
			case "trPr":
				b.inRowProps = true
			case "del":
				if b.inRowProps && b.tableDepth == 1 {
					b.rowDeleted = true
				}
			case "p":
				b.startParagraph()
			case "t":
				text, err := w.text(maxCellText)
				b.write(text)
				return true, err
			case "tab":
				b.write("\t")
			case "br", "cr":
				b.write("\n")
			case "noBreakHyphen":
				b.write("-")
			case "tbl":
				b.tableDepth++
			case "tc":
				b.startCell()
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "p":
				return b.endParagraph(), nil
			case "tc":
				b.endCell()
			case "trPr":
				b.inRowProps = false
			case "tr":
				ok := b.endRow()
				return ok, nil
			case "tbl":
				b.tableDepth = max(b.tableDepth-1, 0)
			}
		}
		return true, nil
	})
	if errors.Is(err, errBudget) {
		b.flush()
	}
	return s.finish(err)
}
