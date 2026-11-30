//go:build linux

package hostmetrics

func systemReading() (Reading, error) { return ReadProc("/proc") }
