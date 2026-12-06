package serversettings

import (
	"strings"
	"testing"
)

func TestTheTableRefusesWhatTheCodeNeverWrites(t *testing.T) {
	w := newWorld(t)
	insert := func(name string, value, sealed any) error {
		_, err := w.db.Exec(`INSERT INTO server_settings (name, value, sealed, updated_at) VALUES (?, ?, ?, 'x')`, name, value, sealed)
		return err
	}
	for _, tt := range []struct {
		name         string
		setting      string
		value, blob  any
		wantRejected bool
	}{
		{"a plain row", "good_name", "v", nil, false},
		{"a sealed row", "good_secret", nil, []byte("sealed"), false},
		{"a value of 4096 bytes", "edge_value", strings.Repeat("a", 4096), nil, false},
		{"a value of 4097 bytes", "long_value", strings.Repeat("a", 4097), nil, true},
		{"4097 bytes of two-byte characters under 4097 characters", "wide_value", strings.Repeat("é", 2049), nil, true},
		{"a NUL inside a value", "nul_value", "a\x00b", nil, true},
		{"both a value and a blob", "both", "v", []byte("s"), true},
		{"neither", "neither", nil, nil, true},
		{"an empty blob", "empty_blob", nil, []byte{}, true},
		{"a blob over 8192 bytes", "huge_blob", nil, make([]byte, 8193), true},
		{"a name with a capital", "Bad_name", "v", nil, true},
		{"a name with a space", "bad name", "v", nil, true},
		{"a name with a newline at the end", "bad_name\n", "v", nil, true},
		{"a name starting with a digit", "9bad", "v", nil, true},
		{"a name with a dash", "bad-name", "v", nil, true},
		{"a name of one letter", "a", "v", nil, true},
		{"a name of 41 letters", strings.Repeat("a", 41), "v", nil, true},
	} {
		err := insert(tt.setting, tt.value, tt.blob)
		if tt.wantRejected && err == nil {
			t.Errorf("%s: the table accepted it", tt.name)
		}
		if !tt.wantRejected && err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}
