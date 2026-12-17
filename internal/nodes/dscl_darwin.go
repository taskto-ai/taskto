package nodes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

func parseDsclValue(out []byte, key string) (string, bool, error) {
	if len(out) == 0 {
		return "", false, nil
	}
	if len(out) > dsclReadLimit || out[len(out)-1] != '\n' || !utf8.Valid(out) || bytes.ContainsAny(out, "\x00\r") {
		return "", false, errDsclOutput
	}
	lines := strings.Split(string(out[:len(out)-1]), "\n")
	rest, ok := strings.CutPrefix(lines[0], key+":")
	if !ok {
		return "", false, errDsclOutput
	}
	value := strings.TrimPrefix(rest, " ")
	switch {
	case rest == "" && len(lines) == 2 && len(lines[1]) > 1 && lines[1][0] == ' ':
		value = lines[1][1:]
	case rest == "" || len(lines) != 1 || rest[0] != ' ':
		return "", false, errDsclOutput
	}
	if value == "" || value[0] == ' ' || strings.ContainsFunc(value, isControl) {
		return "", false, errDsclOutput
	}
	return value, true, nil
}

func isControl(r rune) bool {
	return r < 0x20 || r == 0x7f
}
