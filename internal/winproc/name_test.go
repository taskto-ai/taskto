package winproc_test

import (
	"errors"
	"testing"

	"taskto.ai/taskto/internal/winproc"
)

func TestOnlyAnExecutableIsAProgram(t *testing.T) {
	for path, ok := range map[string]bool{
		`C:\tools\claude.exe`: true, `C:\tools\CLAUDE.EXE`: true,
		`C:\tools\claude.cmd`: false, `C:\tools\claude.CMD`: false, `C:\tools\claude.bat`: false,
		`C:\tools\claude.cmd.`: false, `C:\tools\claude.cmd `: false, `C:\tools\claude.exe.cmd`: false,
		`C:\tools\claude.ps1`: false, `C:\tools\claude`: false, `C:\tools\claude.com`: false,
	} {
		err := winproc.CheckProgramName(path)
		if ok && err != nil {
			t.Errorf("%s refused: %v", path, err)
		}
		if !ok && !errors.Is(err, winproc.ErrShim) {
			t.Errorf("%s = %v, want ErrShim", path, err)
		}
	}
}
