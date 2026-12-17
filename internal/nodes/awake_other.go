//go:build !linux && !darwin && !windows

package nodes

import (
	"errors"
	"time"
)

var errAwakeUnsupported = errors.New("keeping the computer awake is not supported here")

func startAwake(func(time.Duration)) (func(), error) { return nil, errAwakeUnsupported }
