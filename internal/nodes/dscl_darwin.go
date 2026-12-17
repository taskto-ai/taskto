package nodes

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	dsclProgram        = "/usr/bin/dscl"
	dsclTimeout        = 60 * time.Second
	dsclOutputLimit    = 1 << 20
	dsclReadLimit      = 64 << 10
	dsclRecordNotFound = 56
	dsclNativePrefix   = "dsAttrTypeNative:"
	dsclStandardPrefix = "dsAttrTypeStandard:"
	dsclValuesLimit    = 64
)

var (
	errDsclOutput     = errors.New("directory services answered in a form that is not understood")
	errRecordNotFound = errors.New("no such directory record")
)

type dsclFunc func(args ...string) ([]byte, error)

func runDscl(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dsclTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, dsclProgram, args...)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == dsclRecordNotFound:
		return nil, errRecordNotFound
	case errors.As(err, &exit):
		return nil, fmt.Errorf("directory services command failed with status %d", exit.ExitCode())
	case err != nil:
		return nil, fmt.Errorf("run directory services command: %w", err)
	case len(out) > dsclOutputLimit:
		return nil, errDsclOutput
	}
	return out, nil
}

func dsclReadKey(key string) string {
	if key == "IsHidden" {
		return dsclNativePrefix + key
	}
	return key
}

func dsclPlistKey(key string) string {
	if strings.HasPrefix(key, dsclNativePrefix) {
		return key
	}
	return dsclStandardPrefix + key
}

type plistTokens struct{ dec *xml.Decoder }

func (p plistTokens) next() (xml.Token, error) {
	for {
		tok, err := p.dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(t)) == 0 {
				continue
			}
			return string(t), nil
		case xml.Comment:
			return nil, errDsclOutput
		case xml.ProcInst, xml.Directive:
			continue
		}
		return tok, nil
	}
}

func (p plistTokens) start(name string) (xml.StartElement, error) {
	tok, err := p.next()
	if err != nil {
		return xml.StartElement{}, errDsclOutput
	}
	start, ok := tok.(xml.StartElement)
	if !ok || start.Name.Local != name || start.Name.Space != "" {
		return xml.StartElement{}, errDsclOutput
	}
	return start, nil
}

func (p plistTokens) end(name string) error {
	tok, err := p.next()
	if err != nil {
		return errDsclOutput
	}
	if end, ok := tok.(xml.EndElement); !ok || end.Name.Local != name {
		return errDsclOutput
	}
	return nil
}

func (p plistTokens) text(name string) (string, error) {
	var text strings.Builder
	for {
		tok, err := p.dec.Token()
		if err != nil {
			return "", errDsclOutput
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(t)
			if text.Len() > dsclReadLimit {
				return "", errDsclOutput
			}
		case xml.EndElement:
			if t.Name.Local != name {
				return "", errDsclOutput
			}
			return text.String(), nil
		default:
			return "", errDsclOutput
		}
	}
}

func (p plistTokens) strings() ([]string, error) {
	var values []string
	for {
		tok, err := p.next()
		if err != nil {
			return nil, errDsclOutput
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local != "array" {
				return nil, errDsclOutput
			}
			return values, nil
		case xml.StartElement:
			if t.Name.Local != "string" || t.Name.Space != "" || len(values) >= dsclValuesLimit {
				return nil, errDsclOutput
			}
			value, err := p.text("string")
			if err != nil {
				return nil, err
			}
			if value == "" || strings.ContainsFunc(value, isControl) {
				return nil, errDsclOutput
			}
			values = append(values, value)
		default:
			return nil, errDsclOutput
		}
	}
}

func (p plistTokens) done() error {
	if _, err := p.next(); !errors.Is(err, io.EOF) {
		return errDsclOutput
	}
	return nil
}

func parseDsclValues(out []byte, key string) ([]string, error) {
	if len(out) == 0 {
		return nil, nil
	}
	if len(out) > dsclReadLimit || !utf8.Valid(out) || bytes.IndexByte(out, 0) >= 0 {
		return nil, errDsclOutput
	}
	dec := xml.NewDecoder(bytes.NewReader(out))
	dec.Strict = true
	p := plistTokens{dec: dec}
	root, err := p.start("plist")
	if err != nil || len(root.Attr) > 1 || (len(root.Attr) == 1 && (root.Attr[0].Name.Local != "version" || root.Attr[0].Value != "1.0")) {
		return nil, errDsclOutput
	}
	if _, err = p.start("dict"); err != nil {
		return nil, err
	}
	tok, err := p.next()
	if err != nil {
		return nil, errDsclOutput
	}
	var values []string
	if _, isKey := tok.(xml.StartElement); isKey {
		if tok.(xml.StartElement).Name.Local != "key" {
			return nil, errDsclOutput
		}
		name, textErr := p.text("key")
		if textErr != nil || name != dsclPlistKey(key) {
			return nil, errDsclOutput
		}
		if _, err = p.start("array"); err != nil {
			return nil, err
		}
		if values, err = p.strings(); err != nil || len(values) == 0 {
			return nil, errDsclOutput
		}
		if tok, err = p.next(); err != nil {
			return nil, errDsclOutput
		}
	}
	if end, ok := tok.(xml.EndElement); !ok || end.Name.Local != "dict" {
		return nil, errDsclOutput
	}
	if err = p.end("plist"); err != nil {
		return nil, err
	}
	return values, p.done()
}

func parseDsclValue(out []byte, key string) (string, bool, error) {
	values, err := parseDsclValues(out, key)
	if err != nil {
		return "", false, err
	}
	switch len(values) {
	case 0:
		return "", false, nil
	case 1:
		return values[0], true, nil
	}
	return "", false, errDsclOutput
}

func isControl(r rune) bool {
	return r < 0x20 || r == 0x7f
}
