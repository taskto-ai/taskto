//go:build !linux && !darwin

package nodes

import "errors"

var ErrHandoffPolicy = errors.New("protected handoff policy unavailable or insufficient")

func CheckHandoffPolicy() error {
	return ErrHandoffPolicy
}
