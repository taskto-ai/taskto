package winsec

import (
	"errors"
	"testing"
)

func TestSingleComponent(t *testing.T) {
	for _, name := range []string{
		"", ".", "..", "..\\dir", "a/b", "a\\b", "\\root", "C:name", "c:\\file", `\\?\C:\name`, `\\.\NUL`, `\\host\share`,
		"name.", "name ", "name. ", "name:stream", "name::$DATA", "SHORT~1", "p~2.txt", "\x00", "a\n", "\xff",
		"a?", "a*", "a|", "a<", "a>", "a\"", "CON", "con.txt", "PrN .txt", "nul.ini", "AUX..log", "CONIN$", "conout$.txt",
		"com1", "lpt9.txt", "Com¹.md", "LPT²", "cOm³.bin",
	} {
		if err := CheckName(name); !errors.Is(err, ErrName) {
			t.Errorf("CheckName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{".lock", "résumé.txt", "資料", "log 1", "Com10", "lpt", "auxiliary", "console.txt"} {
		if err := CheckName(name); err != nil {
			t.Errorf("CheckName(%q) = %v", name, err)
		}
	}
}
