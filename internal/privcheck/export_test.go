package privcheck

import "testing"

var HasSetuidBit = hasSetuidBit

func SetStandardDirsForTest(t *testing.T, dirs []string) {
	old := standardDirs
	standardDirs = dirs
	t.Cleanup(func() { standardDirs = old })
}

func SetDoasConfsForTest(t *testing.T, confs []string) {
	old := doasConfs
	doasConfs = confs
	t.Cleanup(func() { doasConfs = old })
}
