//go:build !linux && !darwin && !windows

package nodes

import "time"

func startAwake(func(time.Duration)) (func(), error) { return nil, errAwakeUnsupported }
