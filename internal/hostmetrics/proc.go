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
	stat, err := readProcFile(root, "stat")
	if err != nil {
		return Reading{}, err
	}
	if r.CPUBusy, r.CPUTotal, err = ParseStat(stat); err != nil {
		return Reading{}, err
	}
	meminfo, err := readProcFile(root, "meminfo")
	if err != nil {
		return Reading{}, err
	}
	if r.MemTotal, r.MemAvailable, err = ParseMeminfo(meminfo); err != nil {
		return Reading{}, err
	}
	loadavg, err := readProcFile(root, "loadavg")
	if err != nil {
		return Reading{}, err
	}
	if r.Load1, err = ParseLoad(loadavg); err != nil {
		return Reading{}, err
	}
	netdev, err := readProcFile(root, "net/dev")
	if err != nil {
		return Reading{}, err
	}
	if r.NetRxBytes, r.NetTxBytes, err = ParseNetDev(netdev); err != nil {
		return Reading{}, err
	}
	return r, nil
}
