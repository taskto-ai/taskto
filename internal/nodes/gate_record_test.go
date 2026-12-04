package nodes

import (
	"strings"
	"testing"
)

func TestTheGateRecordIsTheCredentialAndTheServerAndNothingElse(t *testing.T) {
	good := gateRecord{credential: testCredential(), server: "https://taskto.example", account: testAccount}
	loopback := gateRecord{credential: testCredential(), server: "http://127.0.0.1:8080", account: testAccount}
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
		"five lines":             {good.encode() + "x\n", gateRecord{}, false},
		"blank fifth line":       {good.encode() + "\n", gateRecord{}, false},
		"the old two lines":      {testCredential() + "\nhttps://taskto.example\n", gateRecord{}, false},
		"no identity line":       {testCredential() + "\nhttps://taskto.example\n7\n", gateRecord{}, false},
		"zero user":              {testCredential() + "\nhttps://taskto.example\n0\n" + testAccount.Identity + "\n", gateRecord{}, false},
		"negative user":          {testCredential() + "\nhttps://taskto.example\n-7\n" + testAccount.Identity + "\n", gateRecord{}, false},
		"user with a plus":       {testCredential() + "\nhttps://taskto.example\n+7\n" + testAccount.Identity + "\n", gateRecord{}, false},
		"user with a leading 0":  {testCredential() + "\nhttps://taskto.example\n07\n" + testAccount.Identity + "\n", gateRecord{}, false},
		"user out of range":      {testCredential() + "\nhttps://taskto.example\n9223372036854775808\n" + testAccount.Identity + "\n", gateRecord{}, false},
		"identity in capitals":   {testCredential() + "\nhttps://taskto.example\n7\n" + strings.ToUpper(testAccount.Identity) + "\n", gateRecord{}, false},
		"short identity":         {testCredential() + "\nhttps://taskto.example\n7\n" + testAccount.Identity[1:] + "\n", gateRecord{}, false},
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
