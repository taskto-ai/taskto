package starterpacks

import (
	"embed"
	"fmt"
	"slices"
	"sort"
	"sync"
)

//go:embed bundled/*.json
var bundledFS embed.FS

var (
	loadOnce sync.Once
	loaded   []Pack
	loadErr  error
)

func Packs() ([]Pack, error) {
	loadOnce.Do(func() { loaded, loadErr = load() })
	if loadErr != nil {
		return nil, loadErr
	}
	return slices.Clone(loaded), nil
}

func Get(id string) (Pack, bool, error) {
	all, err := Packs()
	if err != nil {
		return Pack{}, false, err
	}
	for _, p := range all {
		if p.ID == id {
			return p, true, nil
		}
	}
	return Pack{}, false, nil
}

func load() ([]Pack, error) {
	entries, err := bundledFS.ReadDir("bundled")
	if err != nil {
		return nil, err
	}
	var all []Pack
	seen := map[string]bool{}
	for _, e := range entries {
		raw, err := bundledFS.ReadFile("bundled/" + e.Name())
		if err != nil {
			return nil, err
		}
		p, err := Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("pack %s: %w", e.Name(), err)
		}
		if e.Name() != p.ID+".json" {
			return nil, fmt.Errorf("pack %s: the file is named after the id %q", e.Name(), p.ID)
		}
		if seen[p.ID] {
			return nil, fmt.Errorf("pack %s: the id %q is used twice", e.Name(), p.ID)
		}
		seen[p.ID] = true
		all = append(all, p)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	return all, nil
}
