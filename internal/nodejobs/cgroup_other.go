//go:build unix && !linux

package nodejobs

var cgroupRoot string

func ownCgroup(string) string { return "" }

func killCgroup(string, string, string, int) {}
