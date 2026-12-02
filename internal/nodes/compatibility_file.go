package nodes

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"
)

// CompatibleHandoff consumes a handoff file after the caller has verified the
// child protection, identity and descriptor checks. It closes the original file
// and returns the connection only after the compatibility exchange succeeds.
// The exchange does not authenticate the peer.
func CompatibleHandoff(file *os.File, node bool, deadline time.Time) (net.Conn, error) {
	if file == nil {
		return nil, errors.New("missing handoff file")
	}
	conn, err := net.FileConn(file)
	closeErr := file.Close()
	if err != nil {
		return nil, fmt.Errorf("open handoff connection: %w", err)
	}
	if closeErr != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("close handoff file: %w", closeErr)
	}
	if err := exchangeCompatibility(conn, node, deadline); err != nil {
		return nil, err
	}
	return conn, nil
}
