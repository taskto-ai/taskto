package nodes

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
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

func homeConnectionFileOK(info fs.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&^homeConnectionMode == 0 && ownedByThisUser(info)
}

func readStateFile(root *os.Root, name, what string, maxBytes int) ([]byte, bool, error) {
	notOK := fmt.Errorf("%s must be a regular file of this user, with mode 0600", what)
	file, err := root.OpenFile(name, homeConnectionOpenFlags, 0)
	if errors.Is(err, fs.ErrNotExist) {
		if _, present := root.Lstat(name); present == nil {
			return nil, false, notOK
		}
		return nil, false, nil
	}
	if err != nil {
		return nil, false, notOK
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !homeConnectionFileOK(info) {
		return nil, false, notOK
	}
	link, err := root.Lstat(name)
	if err != nil || link.Mode()&fs.ModeSymlink != 0 || !os.SameFile(info, link) {
		return nil, false, notOK
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil || len(data) > maxBytes {
		return nil, false, fmt.Errorf("%s cannot be read or is too large", what)
	}
	return data, true, nil
}
