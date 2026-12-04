package nodes

import (
	"strings"
	"testing"
)

func TestTheGateRecordIsTheCredentialAndTheServerAndNothingElse(t *testing.T) {
	good := gateRecord{credential: testCredential(), server: "https://taskto.example"}
	loopback := gateRecord{credential: testCredential(), server: "http://127.0.0.1:8080"}
	for name, tc := range map[string]struct {
		data string
		want gateRecord
		ok   bool
	}{
		"https":                  {good.encode(), good, true},
		"loopback http":          {loopback.encode(), loopback, true},
		"empty":                  {"", gateRecord{}, false},
		"credential only":        {testCredential() + "\n", gateRecord{}, false},
		"credential without end": {testCredential(), gateRecord{}, false},
		"three lines":            {good.encode() + "x\n", gateRecord{}, false},
		"blank third line":       {good.encode() + "\n", gateRecord{}, false},
		"no final newline":       {testCredential() + "\nhttps://taskto.example", gateRecord{}, false},
		"carriage returns":       {testCredential() + "\r\nhttps://taskto.example\r\n", gateRecord{}, false},
		"short credential":       {testCredential()[1:] + "\nhttps://taskto.example\n", gateRecord{}, false},
		"credential characters":  {strings.Repeat("!", 43) + "\nhttps://taskto.example\n", gateRecord{}, false},
		"plain http":             {testCredential() + "\nhttp://taskto.example\n", gateRecord{}, false},
		"user in the address":    {testCredential() + "\nhttps://a:b@taskto.example\n", gateRecord{}, false},
		"path in the address":    {testCredential() + "\nhttps://taskto.example/x\n", gateRecord{}, false},
		"another scheme":         {testCredential() + "\nftp://taskto.example\n", gateRecord{}, false},
		"too large":              {testCredential() + "\nhttps://" + strings.Repeat("a", gateRecordLimit) + ".example\n", gateRecord{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseGateRecord([]byte(tc.data))
			if (err == nil) != tc.ok || got != tc.want {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}
