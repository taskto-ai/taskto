package winproc

import (
	"errors"
	"strings"
)

var ErrShim = errors.New("a batch file or script is not started: only a program file is")

func CheckProgramName(program string) error {
	name := strings.TrimRight(program[strings.LastIndexAny(program, `\/`)+1:], ". ")
	if !strings.EqualFold(pathExt(name), ".exe") {
		return ErrShim
	}
	return nil
}

func pathExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}
