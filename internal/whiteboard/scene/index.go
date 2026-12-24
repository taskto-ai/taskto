package scene

import (
	"encoding/json"
	"errors"
	"strings"
)

const (
	digits   = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	maxIndex = 200
)

func indexAt(n int) string {
	width := 1
	for size := len(digits); n >= size; size *= len(digits) {
		n -= size
		width++
	}
	out := make([]byte, width+1)
	out[0] = 'a' + byte(width-1)
	for i := width; i > 0; i-- {
		out[i] = digits[n%len(digits)]
		n /= len(digits)
	}
	return string(out)
}

func isIndex(raw json.RawMessage) error {
	s, err := value[string](raw)
	if err == nil && !validIndex(s) {
		err = errors.New("not an index")
	}
	return err
}

func validIndex(s string) bool {
	if s == "" || len(s) > maxIndex || strings.Trim(s, digits) != "" {
		return false
	}
	whole := 0
	switch head := s[0]; {
	case head >= 'a' && head <= 'z':
		whole = int(head-'a') + 2
	case head >= 'A' && head <= 'Z':
		whole = int('Z'-head) + 2
	default:
		return false
	}
	if len(s) < whole || s == "A"+strings.Repeat("0", 26) {
		return false
	}
	return len(s) == whole || !strings.HasSuffix(s, "0")
}
