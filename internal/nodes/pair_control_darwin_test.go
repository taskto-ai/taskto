//go:build darwin

package nodes

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestThePairingAndGateDirectoriesAreResolvedAndApart(t *testing.T) {
	for _, dir := range []string{pairControlDir, gateLinkDir} {
		if canonicalInstallPath(dir) != dir {
			t.Errorf("%s goes through a link", dir)
		}
		parent := filepath.Dir(dir)
		if resolved, err := filepath.EvalSymlinks(parent); err != nil || resolved != parent {
			t.Errorf("%s resolves to %q: %v", parent, resolved, err)
		}
	}
	if pairControlDir == gateLinkDir || strings.HasPrefix(gateLinkDir, pairControlDir+"/") || strings.HasPrefix(pairControlDir, gateLinkDir+"/") {
		t.Fatal("the pairing directory and the gate's directory must be apart")
	}
}

func TestTheSocketPathsFitTheKernelsLimit(t *testing.T) {
	for _, path := range []string{filepath.Join(pairControlDir, pairControlSocket), filepath.Join(gateLinkDir, gateLinkSocket)} {
		if len(path) >= 104 {
			t.Errorf("%s is %d bytes", path, len(path))
		}
	}
}
