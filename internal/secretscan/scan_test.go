package secretscan

import (
	"slices"
	"strings"
	"testing"
)

func rep(s string, n int) string { return strings.Repeat(s, n) }

func pemBody() string { return rep("QUJD", 16) }

func pem(label string) string {
	return "-----" + "BEGIN " + label + "-----\n" + pemBody() + "\n-----" + "END " + label + "-----\n"
}

var cases = []struct {
	kind     Kind
	positive string
	negative string
}{
	{KindPrivateKey, pem("RSA PRIVATE KEY"), "-----" + "BEGIN PRIVATE KEY-----\n...\n-----" + "END PRIVATE KEY-----"},
	{KindPrivateKey, pem("OPENSSH PRIVATE KEY"), "the header looks like -----" + "BEGIN PRIVATE KEY-----"},
	{KindPrivateKey, "-----" + "BEGIN RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,ABCDEF\n\n" + pemBody(), "-----" + "BEGIN PUBLIC KEY-----\n" + pemBody()},
	{KindAWSAccessKey, "AK" + "IA" + rep("Q7", 8), "AK" + "IA" + rep("Q7", 8) + "Z"},
	{KindAWSAccessKey, "AS" + "IA" + rep("Z3", 8), "AK" + "IA" + "IOSFODNN7" + "EXAMPLE"},
	{KindGitHubToken, "gh" + "p_" + rep("aB3", 12), "gh" + "p_" + rep("aB3", 11)},
	{KindGitHubToken, "github" + "_pat_" + rep("aB3_", 20) + "xy", "github" + "_pat_" + rep("aB3_", 5)},
	{KindGitLabToken, "gl" + "pat-" + rep("aB3_", 5), "gl" + "pat-" + rep("aB3_", 4)},
	{KindSlackToken, "xo" + "xb-" + "1234567890-" + "9876543210-" + rep("aB3", 8), "xo" + "xb-" + "12-34-" + rep("aB3", 8)},
	{KindStripeKey, "sk" + "_live_" + rep("aB3", 10), "sk" + "_test_" + rep("aB3", 10)},
	{KindStripeKey, "rk" + "_live_" + rep("aB3", 10), "sk" + "_live_" + "short"},
	{KindGoogleAPIKey, "AI" + "za" + rep("aB3_", 8) + "abc", "AI" + "za" + rep("aB3_", 4)},
	{KindAIProviderKey, "sk" + "-ant-" + "api03-" + rep("aB3_", 22), "sk" + "-ant-" + "api03-" + "short"},
	{KindAIProviderKey, "sk" + "-proj-" + rep("aB3_", 12), "sk" + "-skip-this-one"},
	{KindAIProviderKey, "sk" + "-" + rep("aB3", 6) + "ab" + "T3Blbk" + "FJ" + rep("aB3", 6) + "ab", "sk" + "-" + rep("aB3", 6) + "ab"},
	{KindNPMToken, "np" + "m_" + rep("aB3", 12), "np" + "m_" + rep("aB3", 11)},
	{KindSendGridKey, "S" + "G." + rep("aB3", 7) + "a" + "." + rep("aB3_", 10) + "abc", "S" + "G." + "short" + "." + "short"},
}

func TestEveryRuleFindsItsSecretAndOnlyIt(t *testing.T) {
	covered := map[Kind]bool{}
	for _, c := range cases {
		covered[c.kind] = true
		got := Scan([]byte("line one\nvalue = " + c.positive + "\n"))
		if !slices.ContainsFunc(got, func(f Finding) bool { return f.Kind == c.kind }) {
			t.Errorf("%s: no finding in %q", c.kind, c.positive[:min(len(c.positive), 12)])
		}
		for _, f := range Scan([]byte(c.negative)) {
			if f.Kind == c.kind {
				t.Errorf("%s: a false positive in %q", c.kind, c.negative[:min(len(c.negative), 12)])
			}
		}
	}
	for _, k := range Kinds() {
		if !covered[k] {
			t.Errorf("%s has no test case", k)
		}
	}
}

func TestAFindingIsItsKindAndLineOnly(t *testing.T) {
	content := "a\nb\n" + "AK" + "IA" + rep("Q7", 8) + "\n\n" + "gh" + "p_" + rep("aB3", 12) + "\n"
	got := Scan([]byte(content))
	want := []Finding{{KindAWSAccessKey, 3}, {KindGitHubToken, 5}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAKeyOnTheSameLineIsReportedOnce(t *testing.T) {
	key := "AK" + "IA" + rep("Q7", 8)
	got := Scan([]byte(key + " " + key))
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestFindingsAreCapped(t *testing.T) {
	key := "AK" + "IA" + rep("Q7", 8)
	got := Scan([]byte(strings.Repeat(key+"\n", MaxFindings*3)))
	if len(got) != MaxFindings {
		t.Fatalf("got %d findings", len(got))
	}
}

func TestPlainTextAndBinaryHoldNothing(t *testing.T) {
	for _, in := range []string{"", "just some notes about AKIA and ghp and sk- prefixes", rep("\x00\xff", 1000)} {
		if got := Scan([]byte(in)); len(got) != 0 {
			t.Errorf("%q: %v", in[:min(len(in), 20)], got)
		}
	}
}

func TestParseMode(t *testing.T) {
	for _, s := range []string{"off", "warn", "block"} {
		if m, ok := ParseMode(s); !ok || string(m) != s {
			t.Errorf("%s: %v %v", s, m, ok)
		}
	}
	for _, s := range []string{"", "on", "BLOCK", "warn "} {
		if _, ok := ParseMode(s); ok {
			t.Errorf("%q was accepted", s)
		}
	}
}
