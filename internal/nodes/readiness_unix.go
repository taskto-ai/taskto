//go:build linux || darwin

package nodes

import "os"

func ProtectAndSignalNodeReady(writer *os.File) error {
	return signalNodeReady(writer, ProtectNodeForHandoff)
}
