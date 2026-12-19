package nodes

import (
	"errors"
	"fmt"
	"slices"
)

const (
	homeConnectionFile     = "home-connection.json"
	homeConnectionMaxBytes = 4 << 10
	homeConnectionMode     = 0o600
)

type homeConnectionSettings struct {
	AllowLAN   bool  `json:"allow_lan"`
	AllowPorts []int `json:"allow_ports"`
}

func (s homeConnectionSettings) portSet() ([]int, error) {
	ports := slices.Clone(homeDefaultPorts)
	seen := make(map[int]bool, len(s.AllowPorts))
	for _, port := range s.AllowPorts {
		if port < 1 || port > 65535 || seen[port] {
			return nil, errors.New("allow_ports holds a port that is out of range or listed twice")
		}
		seen[port] = true
		if !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	if len(ports) > homeMaxAllowedPorts {
		return nil, fmt.Errorf("allow_ports lists more than %d ports", homeMaxAllowedPorts)
	}
	slices.Sort(ports)
	return ports, nil
}
