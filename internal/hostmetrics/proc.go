package hostmetrics

import (
	"errors"
	"io"
	"os"
)

var ErrUnsupported = errors.New("host metrics are not available on this system")

const maxProcFile = 1 << 20

type ReadFunc func() (Reading, error)

func readProcFile(root *os.Root, name string) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxProcFile+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxProcFile {
		return "", errMalformed
	}
	return string(raw), nil
}

func ReadProc(dir string) (Reading, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Reading{}, err
	}
	defer root.Close()
	var r Reading
	parse := func(name string, fn func(string) error) {
		if err != nil {
			return
		}
		var text string
		if text, err = readProcFile(root, name); err == nil {
			err = fn(text)
		}
	}
	parse("stat", func(t string) (e error) { r.CPUBusy, r.CPUTotal, e = ParseStat(t); return })
	parse("meminfo", func(t string) (e error) { r.MemTotal, r.MemAvailable, e = ParseMeminfo(t); return })
	parse("loadavg", func(t string) (e error) { r.Load1, e = ParseLoad(t); return })
	parse("net/dev", func(t string) (e error) { r.NetRxBytes, r.NetTxBytes, e = ParseNetDev(t); return })
	if err != nil {
		return Reading{}, err
	}
	return r, nil
}
