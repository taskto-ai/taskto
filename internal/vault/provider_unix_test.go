//go:build unix

package vault

import (
	"os"
	"testing"
)

func TestProviderExecutableAndParentsMustBeProtected(t *testing.T) {
	for _, dir := range []bool{false, true} {
		mode := os.FileMode(0755)
		if dir {
			mode |= os.ModeDir
		}
		if !trustedProviderPart(mode, 0, dir) || trustedProviderPart(mode, 1000, dir) ||
			trustedProviderPart(mode|0020, 0, dir) || trustedProviderPart(mode|0002, 0, dir) ||
			trustedProviderPart(os.ModeSymlink|0755, 0, dir) || trustedProviderPart(mode, 0, !dir) {
			t.Fatalf("invalid provider path check, directory=%t", dir)
		}
	}
	if trustedProviderPart(0644, 0, false) || trustedProvider("op") || trustedProvider("/tmp/../bin/sh") {
		t.Fatal("unsafe executable accepted")
	}
}
