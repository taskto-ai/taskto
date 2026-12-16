package browser

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func readBrowserPolicy(root registry.Key, path string) ([]string, error) {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer k.Close()
	return k.ReadValueNames(-1)
}

func chromePolicySafe(program string, read func(registry.Key, string) ([]string, error)) bool {
	products := []string{`Google\Chrome`, "Chromium"}
	if strings.EqualFold(filepath.Base(program), "msedge.exe") {
		products = []string{`Microsoft\Edge`}
	}
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		for _, product := range products {
			names, err := read(root, `Software\Policies\`+product)
			if err != nil {
				return false
			}
			for _, key := range names {
				switch strings.ToLower(key) {
				case "userdatadir", "proxysettings", "proxymode", "proxyserver", "proxypacurl", "proxybypasslist":
					return false
				}
			}
		}
	}
	return true
}
