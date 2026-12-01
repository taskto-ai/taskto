package nodes

import "os"

func ProtectAndSignalNodeReady(writer *os.File) error {
	return signalNodeReady(writer, ProtectNodeForHandoff)
}
