//go:build !darwin

package browser

import "errors"

func listGroupMembers(int) ([]groupMember, error) {
	return nil, errors.New("a group's members are read on macOS only")
}
