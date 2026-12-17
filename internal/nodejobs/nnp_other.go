//go:build unix && !linux

package nodejobs

func noNewPrivs() error { return nil }
