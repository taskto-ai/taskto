package serversettings

import (
	"fmt"
	"slices"
	"strings"
)

type IndexEntry struct {
	Name   string
	Group  Group
	Screen bool
	Edits  bool
}

func Groups() []Group {
	out := make([]Group, 0, len(layout))
	for _, l := range layout {
		out = append(out, l.group)
	}
	return out
}

func Index() []IndexEntry {
	descs := Registry()
	pinned := map[string]bool{}
	for _, d := range descs {
		if d.PinnedWith != "" {
			pinned[d.PinnedWith] = true
		}
	}
	byName := map[string]Descriptor{}
	for _, d := range descs {
		byName[d.Name] = d
	}
	var out []IndexEntry
	for _, l := range layout {
		for _, name := range strings.Fields(l.names) {
			d, ok := byName[name]
			if !ok {
				continue
			}
			out = append(out, IndexEntry{Name: name, Group: l.group, Screen: !pinned[d.Flag], Edits: d.Editable})
		}
	}
	return out
}

func checkLayout(descs []Descriptor) error {
	known := map[string]bool{}
	for _, d := range descs {
		known[d.Name] = true
	}
	placed := map[string]Group{}
	var groups []Group
	for _, l := range layout {
		if slices.Contains(groups, l.group) {
			return fmt.Errorf("serversettings: group %q is laid out twice", l.group)
		}
		groups = append(groups, l.group)
		for _, name := range strings.Fields(l.names) {
			switch {
			case !known[name]:
				return fmt.Errorf("serversettings: %s is laid out in %s but isn't a setting", name, l.group)
			case placed[name] != "":
				return fmt.Errorf("serversettings: %s is laid out in %s and in %s", name, placed[name], l.group)
			}
			placed[name] = l.group
		}
	}
	for _, d := range descs {
		switch {
		case placed[d.Name] == "":
			return fmt.Errorf("serversettings: %s is in no group of the layout", d.Name)
		case d.Group != placed[d.Name]:
			return fmt.Errorf("serversettings: %s has group %s but is laid out in %s", d.Name, d.Group, placed[d.Name])
		}
	}
	return nil
}
