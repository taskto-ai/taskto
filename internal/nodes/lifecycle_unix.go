//go:build linux || darwin

package nodes

import "time"

const (
	nodeReadinessTimeout = 10 * time.Second
	nodeHandshakeTimeout = 2 * nodeReadinessTimeout
	gateExchangeTimeout  = nodeHandshakeTimeout
)
