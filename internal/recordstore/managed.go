package recordstore

import (
	"maps"
	"regexp"
	"slices"
	"time"
)

var (
	timePattern  = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	attachmentID = regexp.MustCompile(`^[0-9a-f]{32}$`)
	zonePattern  = regexp.MustCompile(`(Z|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])$`)
	locationKeys = []string{"lat", "lon", "accuracy_m", "captured_at", "source"}
)

func attachments(v any) (float64, bool) {
	items, ok := v.([]any)
	if !ok || len(items) == 0 {
		return 0, false
	}
	seen := map[string]bool{}
	for _, it := range items {
		id, isText := it.(string)
		if !isText || !attachmentID.MatchString(id) || seen[id] {
			return 0, false
		}
		seen[id] = true
	}
	return float64(len(items)), true
}

func location(v any) bool {
	obj, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for k := range obj {
		if !slices.Contains(locationKeys, k) {
			return false
		}
	}
	lat, okLat := numberValue(obj["lat"], false)
	lon, okLon := numberValue(obj["lon"], false)
	if !okLat || !okLon || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return false
	}
	if source, _ := obj["source"].(string); source != "device" && source != "manual" {
		return false
	}
	if acc, given := obj["accuracy_m"]; given {
		if n, isNumber := numberValue(acc, false); !isNumber || n < 0 {
			return false
		}
	}
	at, _ := obj["captured_at"].(string)
	_, err := time.Parse(time.RFC3339, at)
	return err == nil && zonePattern.MatchString(at)
}

func (d Declaration) unmanaged(fields map[string]any) error {
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if f, ok := d.Fields[name]; ok && f.managed() {
			return refuse(name, ManagedField)
		}
	}
	return nil
}
