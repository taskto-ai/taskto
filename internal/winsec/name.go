package winsec

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrObject = errors.New("unsafe Windows file or directory")

var ErrName = errors.New("unsafe Windows file name")

func CheckName(name string) error {
	if strings.Contains(name, "~") {
		return ErrName
	}
	return CheckComponent(name)
}

func CheckComponent(name string) error {
	if name == "" || !utf8.ValidString(name) || strings.ContainsAny(name, "\\/:*?\"<>|") ||
		strings.ContainsFunc(name, unicode.IsControl) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return ErrName
	}
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$":
		return ErrName
	}
	if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		if n := base[3:]; utf8.RuneCountInString(n) == 1 && strings.Contains("0123456789¹²³", n) {
			return ErrName
		}
	}
	return nil
}
