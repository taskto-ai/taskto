//go:build !windows

package nodefolders

func checkName(string) error { return nil }

func checkRootShape(string) error { return nil }
