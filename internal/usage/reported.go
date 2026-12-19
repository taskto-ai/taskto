package usage

import (
	"bytes"
	"encoding/json"
	"strconv"
)

const MaxReportedCount = 1 << 40

type Reported struct{ fields map[string]json.RawMessage }

func ParseReported(raw json.RawMessage) Reported {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return Reported{}
	}
	return Reported{fields: fields}
}

func (r Reported) Present() bool { return r.fields != nil }

func (r Reported) Has(name string) bool {
	v, ok := r.fields[name]
	return ok && !bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}

func (r Reported) Count(name string) *int64 {
	if !r.Has(name) {
		return nil
	}
	n, err := strconv.ParseInt(string(bytes.TrimSpace(r.fields[name])), 10, 64)
	if err != nil || n < 0 || n > MaxReportedCount {
		return nil
	}
	return &n
}

func (r Reported) Text(name string) (string, bool) {
	if !r.Has(name) {
		return "", false
	}
	var s string
	if err := json.Unmarshal(r.fields[name], &s); err != nil {
		return "", false
	}
	return s, true
}
