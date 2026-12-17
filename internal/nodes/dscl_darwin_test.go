package nodes

import (
	"errors"
	"strings"
	"testing"
)

func TestTheOutputOfARealReadIsParsedByKey(t *testing.T) {
	for key, c := range map[string]struct{ out, want string }{
		"GeneratedUID":     {"GeneratedUID: B27234FC-FDE5-4DF2-AAB7-3C93189EEE86\n", "B27234FC-FDE5-4DF2-AAB7-3C93189EEE86"},
		"NFSHomeDirectory": {"NFSHomeDirectory: /Users/toor\n", "/Users/toor"},
		"RealName":         {"RealName:\n Toor The Admin\n", "Toor The Admin"},
		"RecordName":       {"RecordName: staff BUILTIN\\Users\n", "staff BUILTIN\\Users"},
		"Password":         {"Password: *\n", "*"},
		"UniqueID":         {"UniqueID: 501\n", "501"},
	} {
		got, present, err := parseDsclValue([]byte(c.out), key)
		if err != nil || !present || got != c.want {
			t.Errorf("%s: %q %v %v", key, got, present, err)
		}
	}
}

func TestAKeyThatIsNotSetReadsAsNothing(t *testing.T) {
	got, present, err := parseDsclValue(nil, "Comment")
	if err != nil || present || got != "" {
		t.Fatalf("%q %v %v", got, present, err)
	}
}

func TestTheNativeKeyOfAHiddenAccountIsRead(t *testing.T) {
	key := dsclReadKey("IsHidden")
	if key != "dsAttrTypeNative:IsHidden" || dsclReadKey("UniqueID") != "UniqueID" {
		t.Fatalf("key %q", key)
	}
	got, present, err := parseDsclValue([]byte("dsAttrTypeNative:IsHidden: 1\n"), key)
	if err != nil || !present || got != "1" {
		t.Fatalf("%q %v %v", got, present, err)
	}
	if _, _, err = parseDsclValue([]byte("IsHidden: 1\n"), key); !errors.Is(err, errDsclOutput) {
		t.Fatalf("the plain key was taken for the native one: %v", err)
	}
}

func TestOutputThatIsNotExactlyTheRequestedKeyIsRefused(t *testing.T) {
	for name, out := range map[string]string{
		"no final newline":             "Comment: a",
		"a forged key after a value":   "Comment:\n x\nUniqueID: 0\n",
		"a forged key after a line":    "Comment: a\nUniqueID: 0\n",
		"the key repeated":             "Comment: a\nComment: b\n",
		"another key":                  "UniqueID: 1\n",
		"two continuation lines":       "Comment:\n a b\n c d\n",
		"a stray continuation":         "Comment: a\n b\n",
		"a continuation with nothing":  "Comment:\n",
		"an empty continuation":        "Comment:\n \n",
		"a continuation that is no":    "Comment:\nUniqueID: 1\n",
		"an empty value":               "Comment: \n",
		"no space after the colon":     "Comment:a\n",
		"two spaces after the colon":   "Comment:  a\n",
		"two spaces in a continuation": "Comment:\n  a\n",
		"a NUL":                        "Comment: a\x00b\n",
		"a carriage return":            "Comment: a\r\n",
		"a tab":                        "Comment: a\tb\n",
		"an escape":                    "Comment: a\x1bb\n",
		"invalid UTF-8":                "Comment: \xff\n",
		"a blank line":                 "\n",
		"a lookalike prefix":           "Comment2: a\n",
		"an error text":                "<dscl_cmd> DS Error: -14136 (eDSRecordNotFound)\n",
		"too long":                     "Comment: " + strings.Repeat("a", dsclReadLimit) + "\n",
	} {
		if got, _, err := parseDsclValue([]byte(out), "Comment"); !errors.Is(err, errDsclOutput) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
}

func TestAValueThatLooksLikeAnAbsenceOrAnotherKeyIsOnlyAValue(t *testing.T) {
	for _, value := range []string{"No such key: UniqueID", "UniqueID: 0", "a: b"} {
		got, present, err := parseDsclValue([]byte("Comment: "+value+"\n"), "Comment")
		if err != nil || !present || got != value {
			t.Errorf("%q: %q %v %v", value, got, present, err)
		}
	}
}

func TestTheRealDirectoryAnswersAsTheParserExpects(t *testing.T) {
	for key, want := range map[string]string{"UniqueID": "0", "NoSuchAttributeOfTheRecord": ""} {
		out, err := runDscl(".", "-read", "/Users/root", key)
		if err != nil {
			t.Fatal(err)
		}
		got, present, err := parseDsclValue(out, key)
		if err != nil || got != want || present != (want != "") {
			t.Fatalf("%s: %q %q %v %v", key, out, got, present, err)
		}
	}
	if out, err := runDscl(".", "-read", "/Users/_spotlight", "UserShell"); err != nil {
		t.Fatal(err)
	} else if got, present, e := parseDsclValue(out, "UserShell"); e != nil || !present || got != "/usr/bin/false" {
		t.Fatalf("%q %q %v %v", out, got, present, e)
	}
	if _, err := runDscl(".", "-read", "/Users/_taskto-ci-never-made", "UniqueID"); !errors.Is(err, errRecordNotFound) {
		t.Fatalf("a missing record: %v", err)
	}
	if _, err := runDscl(".", "-list", "/NoSuchRecordType"); err == nil || errors.Is(err, errRecordNotFound) {
		t.Fatalf("another failure: %v", err)
	}
}
