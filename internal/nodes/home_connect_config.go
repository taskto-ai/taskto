package nodes

import (
	"bytes"
	"encoding/json"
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

func loadHomeConnectionSettings(stateDir string) (homeConnectionSettings, error) {
	root, err := os.OpenRoot(stateDir)
	if err != nil {
		return homeConnectionSettings{}, err
	}
	defer func() { _ = root.Close() }()
	file, err := root.OpenFile(homeConnectionFile, homeConnectionOpenFlags, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return homeConnectionSettings{}, nil
	}
	if err != nil {
		return homeConnectionSettings{}, errors.New("the home connection file must be a regular file of this user, with mode 0600")
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !homeConnectionFileOK(info) {
		return homeConnectionSettings{}, errors.New("the home connection file must be a regular file of this user, with mode 0600")
	}
	link, err := root.Lstat(homeConnectionFile)
	if err != nil || link.Mode()&fs.ModeSymlink != 0 || !os.SameFile(info, link) {
		return homeConnectionSettings{}, errors.New("the home connection file must be a regular file of this user, with mode 0600")
	}
	data, err := io.ReadAll(io.LimitReader(file, homeConnectionMaxBytes+1))
	if err != nil || len(data) > homeConnectionMaxBytes {
		return homeConnectionSettings{}, errors.New("the home connection file cannot be read or is too large")
	}
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return homeConnectionSettings{}, errors.New("the home connection file is not valid")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var settings homeConnectionSettings
	if err := decoder.Decode(&settings); err != nil {
		return homeConnectionSettings{}, errors.New("the home connection file is not valid")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return homeConnectionSettings{}, errors.New("the home connection file has data after its object")
	}
	if _, err := settings.portSet(); err != nil {
		return homeConnectionSettings{}, err
	}
	return settings, nil
}
