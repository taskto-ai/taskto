package nodes

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"
)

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
