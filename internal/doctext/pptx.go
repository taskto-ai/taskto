package doctext

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
)

func readPptx(a *archive, s *sink) error {
	slides, err := slideParts(a)
	if err != nil {
		return s.finish(err)
	}
	if len(slides) == 0 {
		return fmt.Errorf("%w: the presentation has no slides", ErrCorrupt)
	}
	for i, name := range slides {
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
		s.reached = fmt.Sprintf("slide %d", i+1)
		if !s.add(fmt.Sprintf("## Slide %d\n", i+1)) {
			break
		}
		if !a.has(name) {
			s.note(fmt.Sprintf("slide %d is missing from the file", i+1))
			continue
		}
		if err := s.finish(readSlide(a, name, s)); err != nil {
			return err
		}
	}
	return nil
}

func slideParts(a *archive) ([]string, error) {
	rels, err := a.relationships("ppt/_rels/presentation.xml.rels")
	if err != nil {
		return nil, err
	}
	var slides []string
	found := false
	if a.has("ppt/presentation.xml") {
		err = a.walk("ppt/presentation.xml", func(_ *walker, t xml.Token) (bool, error) {
			if se, ok := t.(xml.StartElement); ok && se.Name.Local == "sldId" {
				if r, ok := rels[relAttr(se, "id")]; ok {
					slides = append(slides, r.target)
					found = found || a.has(r.target)
				}
			}
			return true, nil
		})
		if err != nil {
			return nil, err
		}
	}
	if found {
		return slides, nil
	}
	slides = a.names("ppt/slides/slide", ".xml")
	slices.SortFunc(slides, func(x, y string) int {
		return cmp.Or(cmp.Compare(slideNumber(x), slideNumber(y)), strings.Compare(x, y))
	})
	return slides, nil
}

func slideNumber(name string) int {
	digits := strings.TrimSuffix(strings.TrimPrefix(path.Base(name), "slide"), ".xml")
	n, err := strconv.Atoi(digits)
	if err != nil {
		return 1 << 30
	}
	return n
}

func readSlide(a *archive, name string, s *sink) error {
	b := &textBlocks{s: s, skipEmpty: true}
	return a.walk(name, func(w *walker, t xml.Token) (bool, error) {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "Fallback":
				return true, w.skip()
			case "p":
				b.startParagraph()
			case "t":
				text, err := w.text(maxCellText)
				b.write(text)
				return true, err
			case "br":
				b.write("\n")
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
			case "tr":
				return b.endRow(), nil
			case "tbl":
				b.tableDepth = max(b.tableDepth-1, 0)
			}
		}
		return true, nil
	})
}
