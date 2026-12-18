//go:build !linux && !darwin && !windows

package nodes

import "context"

func nodeLocalDoctor(context.Context) []DoctorLine { return nil }
