package nodes

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const adminRecordNames = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>dsAttrTypeStandard:RecordName</key>
	<array>
		<string>admin</string>
		<string>BUILTIN\Administrators</string>
	</array>
</dict>
</plist>
`

func TestTheOutputOfARealReadIsParsedByKey(t *testing.T) {
	for key, c := range map[string]struct{ out, want string }{
		"GeneratedUID":     {string(plistDocument("dsAttrTypeStandard:GeneratedUID", "B27234FC-FDE5-4DF2-AAB7-3C93189EEE86")), "B27234FC-FDE5-4DF2-AAB7-3C93189EEE86"},
		"NFSHomeDirectory": {string(plistDocument("dsAttrTypeStandard:NFSHomeDirectory", "/Users/toor")), "/Users/toor"},
		"RealName":         {string(plistDocument("dsAttrTypeStandard:RealName", "Toor The Admin")), "Toor The Admin"},
		"Password":         {string(plistDocument("dsAttrTypeStandard:Password", "*")), "*"},
		"UniqueID":         {string(plistDocument("dsAttrTypeStandard:UniqueID", "501")), "501"},
		"Comment":          {string(plistDocument("dsAttrTypeStandard:Comment", "a & b <c>")), "a & b <c>"},
	} {
		got, present, err := parseDsclValue([]byte(c.out), key)
		if err != nil || !present || got != c.want {
			t.Errorf("%s: %q %v %v", key, got, present, err)
		}
	}
}

func TestAKeyThatIsNotSetReadsAsNothing(t *testing.T) {
	for name, out := range map[string][]byte{"no output": nil, "an empty dictionary": plistDocument("dsAttrTypeStandard:Comment")} {
		got, present, err := parseDsclValue(out, "Comment")
		if err != nil || present || got != "" {
			t.Errorf("%s: %q %v %v", name, got, present, err)
		}
	}
}

func TestAnAttributeWithSeveralValuesIsNotTakenForOne(t *testing.T) {
	values, err := parseDsclValues([]byte(adminRecordNames), "RecordName")
	if err != nil || len(values) != 2 || values[0] != "admin" || values[1] != `BUILTIN\Administrators` {
		t.Fatalf("%q %v", values, err)
	}
	if got, present, err := parseDsclValue([]byte(adminRecordNames), "RecordName"); !errors.Is(err, errDsclOutput) || present || got != "" {
		t.Fatalf("a single read of two values: %q %v %v", got, present, err)
	}
	two := plistDocument("dsAttrTypeStandard:NFSHomeDirectory", "/Users/alice", "backup")
	if got, _, err := parseDsclValue(two, "NFSHomeDirectory"); !errors.Is(err, errDsclOutput) {
		t.Fatalf("the home of two values: %q %v", got, err)
	}
	d := directoryAccounts{run: func(args ...string) ([]byte, error) { return two, nil }}
	if _, err := d.readRecord("/Users/alice", "NFSHomeDirectory"); !errors.Is(err, errDsclOutput) {
		t.Fatalf("a record read: %v", err)
	}
	f := newFakeDirectory()
	f.add("/Users/alice", map[string]string{"UniqueID": "501", "PrimaryGroupID": "20", "NFSHomeDirectory": "/Users/alice" + multiValueSeparator + "backup"})
	if _, err := (directoryAccounts{run: f.run}).lookupPerson("alice"); !errors.Is(err, errDsclOutput) {
		t.Fatalf("a person with two homes: %v", err)
	}
}

func TestTheNativeKeyOfAHiddenAccountIsRead(t *testing.T) {
	key := dsclReadKey("IsHidden")
	if key != "dsAttrTypeNative:IsHidden" || dsclReadKey("UniqueID") != "UniqueID" {
		t.Fatalf("key %q", key)
	}
	got, present, err := parseDsclValue(plistDocument("dsAttrTypeNative:IsHidden", "1"), key)
	if err != nil || !present || got != "1" {
		t.Fatalf("%q %v %v", got, present, err)
	}
	if _, _, err = parseDsclValue(plistDocument("dsAttrTypeStandard:IsHidden", "1"), key); !errors.Is(err, errDsclOutput) {
		t.Fatalf("the standard key was taken for the native one: %v", err)
	}
}

func TestOutputThatIsNotExactlyTheRequestedKeyIsRefused(t *testing.T) {
	const head = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<plist version=\"1.0\">\n"
	const comment = "dsAttrTypeStandard:Comment"
	wrap := func(body string) string { return head + body + "</plist>\n" }
	for name, out := range map[string]string{
		"no final element":            head + "<dict/>\n",
		"another key":                 string(plistDocument("dsAttrTypeStandard:UniqueID", "1")),
		"a lookalike prefix":          string(plistDocument("dsAttrTypeStandard:Comment2", "a")),
		"no prefix":                   string(plistDocument("Comment", "a")),
		"two keys":                    wrap("<dict><key>" + comment + "</key><array><string>a</string></array><key>dsAttrTypeStandard:UniqueID</key><array><string>0</string></array></dict>"),
		"the key repeated":            wrap("<dict><key>" + comment + "</key><array><string>a</string></array><key>" + comment + "</key><array><string>b</string></array></dict>"),
		"an empty value":              string(plistDocument(comment, "")),
		"a value that is no string":   wrap("<dict><key>" + comment + "</key><array><integer>1</integer></array></dict>"),
		"a value outside an array":    wrap("<dict><key>" + comment + "</key><string>a</string></dict>"),
		"a key with no value":         wrap("<dict><key>" + comment + "</key></dict>"),
		"a nested element in a value": wrap("<dict><key>" + comment + "</key><array><string><b>a</b></string></array></dict>"),
		"an empty array":              wrap("<dict><key>" + comment + "</key><array></array></dict>"),
		"a NUL":                       wrap("<dict><key>" + comment + "</key><array><string>a\x00b</string></array></dict>"),
		"a newline":                   string(plistDocument(comment, "a\nb")),
		"a tab":                       string(plistDocument(comment, "a\tb")),
		"an escape":                   wrap("<dict><key>" + comment + "</key><array><string>a\x1bb</string></array></dict>"),
		"an escaped escape":           wrap("<dict><key>" + comment + "</key><array><string>a&#27;b</string></array></dict>"),
		"invalid UTF-8":               wrap("<dict><key>" + comment + "</key><array><string>\xff</string></array></dict>"),
		"a comment":                   wrap("<!-- x --><dict/>"),
		"text outside the elements":   wrap("x<dict/>"),
		"text in the dictionary":      wrap("<dict>x</dict>"),
		"a second dictionary":         wrap("<dict/><dict/>"),
		"a trailing element":          wrap("<dict/>") + "<dict/>",
		"another root":                "<?xml version=\"1.0\"?><dict/>",
		"another version":             strings.Replace(wrap("<dict/>"), "1.0\">", "2.0\">", 1),
		"an extra root attribute":     strings.Replace(wrap("<dict/>"), "<plist ", "<plist x=\"y\" ", 1),
		"not a document":              "dsAttrTypeStandard:Comment: a\n",
		"an error text":               "<dscl_cmd> DS Error: -14136 (eDSRecordNotFound)\n",
		"too long":                    string(plistDocument(comment, strings.Repeat("a", dsclReadLimit))),
		"too many values":             string(plistDocument(comment, strings.Split(strings.Repeat("a,", dsclValuesLimit+1), ",")[:dsclValuesLimit+1]...)),
	} {
		if got, err := parseDsclValues([]byte(out), "Comment"); !errors.Is(err, errDsclOutput) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
}

func TestAValueThatLooksLikeAnAbsenceOrAnotherKeyIsOnlyAValue(t *testing.T) {
	for _, value := range []string{"No such key: UniqueID", "UniqueID: 0", "a: b", " leading", "two  spaces"} {
		got, present, err := parseDsclValue(plistDocument("dsAttrTypeStandard:Comment", value), "Comment")
		if err != nil || !present || got != value {
			t.Errorf("%q: %q %v %v", value, got, present, err)
		}
	}
}

func TestTheRealDirectoryAnswersAsTheParserExpects(t *testing.T) {
	for key, want := range map[string]string{"UniqueID": "0", "NoSuchAttributeOfTheRecord": ""} {
		out, err := runDscl("-plist", ".", "-read", "/Users/root", key)
		if err != nil {
			t.Fatal(err)
		}
		got, present, err := parseDsclValue(out, key)
		if err != nil || got != want || present != (want != "") {
			t.Fatalf("%s: %q %q %v %v", key, out, got, present, err)
		}
	}
	if out, err := runDscl("-plist", ".", "-read", "/Users/_spotlight", "UserShell"); err != nil {
		t.Fatal(err)
	} else if got, present, e := parseDsclValue(out, "UserShell"); e != nil || !present || got != "/usr/bin/false" {
		t.Fatalf("%q %q %v %v", out, got, present, e)
	}
	out, err := runDscl("-plist", ".", "-read", "/Groups/admin", "RecordName")
	if err != nil {
		t.Fatal(err)
	}
	if values, e := parseDsclValues(out, "RecordName"); e != nil || len(values) < 2 || values[0] != "admin" {
		t.Fatalf("%q %q %v", out, values, e)
	}
	if _, _, e := parseDsclValue(out, "RecordName"); !errors.Is(e, errDsclOutput) {
		t.Fatalf("a record with two names was read as one: %v", e)
	}
	if _, err = runDscl("-plist", ".", "-read", "/Users/_taskto-ci-never-made", "UniqueID"); !errors.Is(err, errRecordNotFound) {
		t.Fatalf("a missing record: %v", err)
	}
	if _, err = runDscl(".", "-list", "/NoSuchRecordType"); err == nil || errors.Is(err, errRecordNotFound) {
		t.Fatalf("another failure: %v", err)
	}
}

func TestOutputOverTheLimitKillsTheChildAndIsRefused(t *testing.T) {
	started := time.Now()
	out, err := runCommand(nil, func(ctx context.Context) *exec.Cmd { return exec.CommandContext(ctx, "/usr/bin/yes") })
	if !errors.Is(err, errDsclOutput) || out != nil {
		t.Fatalf("endless output: %d bytes, %v", len(out), err)
	}
	if time.Since(started) > 20*time.Second {
		t.Errorf("the child ran for %v", time.Since(started))
	}
	over := func(ctx context.Context) *exec.Cmd {
		return exec.CommandContext(ctx, "/usr/bin/head", "-c", "65537", "/dev/zero")
	}
	if out, err = runCommand(nil, over); !errors.Is(err, errDsclOutput) || out != nil {
		t.Fatalf("one byte over: %d bytes, %v", len(out), err)
	}
	exact := func(ctx context.Context) *exec.Cmd {
		return exec.CommandContext(ctx, "/usr/bin/head", "-c", "65536", "/dev/zero")
	}
	if out, err = runCommand(nil, exact); err != nil || len(out) != dsclOutputLimit {
		t.Fatalf("exactly the limit: %d bytes, %v", len(out), err)
	}
	small := func(ctx context.Context) *exec.Cmd { return exec.CommandContext(ctx, "/bin/echo", "ok") }
	if out, err = runCommand(nil, small); err != nil || string(out) != "ok\n" {
		t.Fatalf("a small output: %q %v", out, err)
	}
}
