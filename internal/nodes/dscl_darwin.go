package nodes

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	dsclProgram        = "/usr/bin/dscl"
	dsclTimeout        = 60 * time.Second
	dsclReadLimit      = 64 << 10
	dsclOutputLimit    = dsclReadLimit
	dsclKillDelay      = 5 * time.Second
	dsclRecordNotFound = 56
	dsclNativePrefix   = "dsAttrTypeNative:"
	dsclStandardPrefix = "dsAttrTypeStandard:"
	dsclValuesLimit    = 64

	dsclAccountPolicyKey = dsclNativePrefix + "accountPolicyData"
)

var (
	errDsclOutput     = errors.New("directory services answered in a form that is not understood")
	errRecordNotFound = errors.New("no such directory record")
)

type dsclFunc func(args ...string) ([]byte, error)

type cappedBuffer struct {
	buf    bytes.Buffer
	limit  int
	over   bool
	cancel context.CancelFunc
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.over || c.buf.Len()+len(p) > c.limit {
		c.over = true
		c.cancel()
		return 0, errDsclOutput
	}
	return c.buf.Write(p)
}

func runDscl(args ...string) ([]byte, error) {
	return runDsclHolding(nil)(args...)
}

func runDsclHolding(lock *os.File) dsclFunc {
	return func(args ...string) ([]byte, error) {
		return runCommand(lock, func(ctx context.Context) *exec.Cmd { return exec.CommandContext(ctx, dsclProgram, args...) })
	}
}

func runCommand(lock *os.File, build func(ctx context.Context) *exec.Cmd) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dsclTimeout)
	defer cancel()
	cmd := build(ctx)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	cmd.WaitDelay = dsclKillDelay
	if lock != nil {
		cmd.ExtraFiles = []*os.File{lock}
	}
	out := &cappedBuffer{limit: dsclOutputLimit, cancel: cancel}
	cmd.Stdout = out
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case out.over:
		return nil, errDsclOutput
	case errors.As(err, &exit) && exit.ExitCode() == dsclRecordNotFound:
		return nil, errRecordNotFound
	case errors.As(err, &exit):
		return nil, fmt.Errorf("directory services command failed with status %d", exit.ExitCode())
	case err != nil:
		return nil, fmt.Errorf("run directory services command: %w", err)
	}
	return out.buf.Bytes(), nil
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

func (p plistTokens) strings(allowLayout bool) ([]string, error) {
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
			if value == "" || strings.ContainsFunc(value, func(r rune) bool { return isControl(r) && !(allowLayout && (r == '\n' || r == '\t')) }) {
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

func parseDsclRecord(out []byte, requested []string) (map[string][]string, error) {
	record := map[string][]string{}
	if len(out) == 0 {
		return record, nil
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
	for {
		tok, err := p.next()
		if err != nil {
			return nil, errDsclOutput
		}
		if end, ok := tok.(xml.EndElement); ok {
			if end.Name.Local != "dict" {
				return nil, errDsclOutput
			}
			break
		}
		if start, ok := tok.(xml.StartElement); !ok || start.Name.Local != "key" || start.Name.Space != "" || len(record) >= dsclValuesLimit {
			return nil, errDsclOutput
		}
		name, err := p.text("key")
		if err != nil || (requested != nil && !slices.Contains(requested, name)) {
			return nil, errDsclOutput
		}
		if _, dup := record[name]; dup {
			return nil, errDsclOutput
		}
		if _, err = p.start("array"); err != nil {
			return nil, err
		}
		values, err := p.strings(requested == nil && name == dsclAccountPolicyKey)
		if err != nil || len(values) == 0 {
			return nil, errDsclOutput
		}
		record[name] = values
	}
	if err = p.end("plist"); err != nil {
		return nil, err
	}
	return record, p.done()
}

func parseDsclValues(out []byte, key string) ([]string, error) {
	record, err := parseDsclRecord(out, []string{dsclPlistKey(key)})
	if err != nil {
		return nil, err
	}
	return record[dsclPlistKey(key)], nil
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
