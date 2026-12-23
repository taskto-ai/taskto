package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
)

const maxLocalTerminalFolders = 32

func validateLocalTerminals(cfg *Config) error {
	if !cfg.LocalTerminals {
		return nil
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	switch {
	case cfg.CLIWorkers != "local":
		return errors.New("config: -local-terminals needs -cli-workers local")
	case cfg.UnsafePrivilegedAgents:
		return errors.New("config: -local-terminals can't be used with -unsafe-privileged-agents")
	case err != nil || !LoopbackHost(host):
		return errors.New("config: -local-terminals needs a server only this machine reaches: set -addr to a loopback address, such as 127.0.0.1:8080")
	case cfg.PublicURL != "":
		return errors.New("config: -local-terminals can't be used with -public-url: a local terminal is only for a browser on this machine")
	}
	return nil
}

func LoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func ParseLocalTerminalFolders(v string) ([]string, error) {
	if strings.TrimSpace(v) == "" {
		return nil, nil
	}
	var folders []string
	for part := range strings.SplitSeq(v, ",") {
		folder := strings.TrimSpace(part)
		switch {
		case !filepath.IsAbs(folder) || filepath.Clean(folder) != folder || strings.ContainsAny(folder, "\x00\r\n"):
			return nil, fmt.Errorf("want absolute paths separated by commas, not %q", folder)
		case slices.Contains(folders, folder):
			return nil, fmt.Errorf("%q is named twice", folder)
		}
		folders = append(folders, folder)
	}
	if len(folders) > maxLocalTerminalFolders {
		return nil, fmt.Errorf("at most %d folders", maxLocalTerminalFolders)
	}
	return folders, nil
}
