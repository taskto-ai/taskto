package scene

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

var errKind = errors.New("a value of the wrong kind")

func Marshal(v any) (json.RawMessage, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

func object(raw json.RawMessage, keys ...string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return nil, errKind
	}
	out := make(map[string]json.RawMessage, len(keys))
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, errKind
		}
		key, _ := token.(string)
		_, twice := out[key]
		var value json.RawMessage
		if twice || !slices.Contains(keys, key) || dec.Decode(&value) != nil {
			return nil, errKind
		}
		out[key] = value
	}
	return out, nil
}

var (
	bindingKeys = []string{"elementId", "focus", "gap", "fixedPoint"}
	boundKeys   = []string{"id", "type"}
	segmentKeys = []string{"start", "end", "index"}
	roundKeys   = []string{"type", "value"}
	cropKeys    = []string{"x", "y", "width", "height", "naturalWidth", "naturalHeight"}
	altKeys     = []string{"alt"}

	objectKeys = map[string][]string{"startBinding": bindingKeys, "endBinding": bindingKeys, "roundness": roundKeys, "crop": cropKeys}
	listKeys   = map[string][]string{"boundElements": boundKeys, "fixedSegments": segmentKeys}
)

func onlyKnown(fields map[string]json.RawMessage) error {
	own := typeChecks[stringOf(fields["type"])]
	for key, value := range fields {
		if commonChecks[key] == nil && own[key] == nil {
			delete(fields, key)
			continue
		}
		var err error
		if keys, nested := objectKeys[key]; nested {
			fields[key], err = pick(value, keys)
		} else if keys, nested := listKeys[key]; nested {
			fields[key], err = pickEach(value, keys)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func readAs[T any](raw json.RawMessage) (v T, ok bool) {
	ok = json.Unmarshal(raw, &v) == nil
	return v, ok
}

func pick(raw json.RawMessage, keys []string) (json.RawMessage, error) {
	fields, ok := readAs[map[string]json.RawMessage](raw)
	if !ok || fields == nil {
		return raw, nil
	}
	for key := range fields {
		if !slices.Contains(keys, key) {
			delete(fields, key)
		}
	}
	return Marshal(fields)
}

func pickEach(raw json.RawMessage, keys []string) (json.RawMessage, error) {
	list, ok := readAs[[]json.RawMessage](raw)
	if !ok || list == nil {
		return raw, nil
	}
	for i, one := range list {
		kept, err := pick(one, keys)
		if err != nil {
			return nil, err
		}
		list[i] = kept
	}
	return Marshal(list)
}
