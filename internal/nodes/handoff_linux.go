package nodes

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

var ErrHandoffPolicy = errors.New("protected handoff policy unavailable or insufficient")

func CheckHandoffPolicy() error {
	return checkHandoffPolicy(os.ReadFile, "/proc/sys/kernel/yama/ptrace_scope")
}

func checkHandoffPolicy(readFile func(string) ([]byte, error), path string) error {
	value, err := readFile(path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrHandoffPolicy, err)
	}
	switch strings.TrimSuffix(string(value), "\n") {
	case "1", "2", "3":
		return nil
	default:
		return ErrHandoffPolicy
	}
}
