package hostmetrics

import (
	"bufio"
	"errors"
	"strconv"
	"strings"
)

var errMalformed = errors.New("a /proc file is not in the expected form")

type Reading struct {
	CPUBusy, CPUTotal      uint64
	MemTotal, MemAvailable uint64
	Load1                  float64
	NetRxBytes, NetTxBytes uint64
}

func ParseStat(text string) (busy, total uint64, err error) {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 || fields[0] != "cpu" {
			continue
		}
		if len(fields) < 5 {
			return 0, 0, errMalformed
		}
		var jiffies [8]uint64
		for i := 0; i < len(jiffies) && i+1 < len(fields); i++ {
			n, err := strconv.ParseUint(fields[i+1], 10, 64)
			if err != nil {
				return 0, 0, errMalformed
			}
			jiffies[i] = n
			total += n
		}
		idle := jiffies[3] + jiffies[4]
		if idle > total {
			return 0, 0, errMalformed
		}
		return total - idle, total, nil
	}
	return 0, 0, errMalformed
}

func ParseMeminfo(text string) (total, available uint64, err error) {
	var haveTotal, haveAvailable bool
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		name, rest, found := strings.Cut(sc.Text(), ":")
		if !found || (name != "MemTotal" && name != "MemAvailable") {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) != 2 || fields[1] != "kB" {
			return 0, 0, errMalformed
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil || kb > ^uint64(0)/1024 {
			return 0, 0, errMalformed
		}
		if name == "MemTotal" {
			total, haveTotal = kb*1024, true
		} else {
			available, haveAvailable = kb*1024, true
		}
	}
	if !haveTotal || !haveAvailable || total == 0 || available > total {
		return 0, 0, errMalformed
	}
	return total, available, nil
}

func ParseLoad(text string) (float64, error) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return 0, errMalformed
	}
	load, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || load < 0 || load != load {
		return 0, errMalformed
	}
	return load, nil
}

func ParseNetDev(text string) (rx, tx uint64, err error) {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		name, rest, found := strings.Cut(sc.Text(), ":")
		if !found {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 9 {
			return 0, 0, errMalformed
		}
		received, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0, 0, errMalformed
		}
		sent, err := strconv.ParseUint(fields[8], 10, 64)
		if err != nil {
			return 0, 0, errMalformed
		}
		if strings.TrimSpace(name) == "lo" {
			continue
		}
		rx += received
		tx += sent
	}
	return rx, tx, nil
}

func cpuPercent(prev, cur Reading) (float64, bool) {
	if cur.CPUTotal <= prev.CPUTotal || cur.CPUBusy < prev.CPUBusy {
		return 0, false
	}
	busy := float64(cur.CPUBusy - prev.CPUBusy)
	total := float64(cur.CPUTotal - prev.CPUTotal)
	if busy > total {
		return 0, false
	}
	return busy / total * 100, true
}

func perSecond(prev, cur uint64, seconds float64) (float64, bool) {
	if cur < prev || seconds <= 0 {
		return 0, false
	}
	return float64(cur-prev) / seconds, true
}
