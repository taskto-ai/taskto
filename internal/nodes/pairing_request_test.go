package nodes

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
)

func testPairCode() string { return strings.TrimSuffix(strings.Repeat("ABC2-", 8), "-") }

func testPairRequest() pairRequest {
	return pairRequest{Server: "https://taskto.example", Code: testPairCode(), Name: "Work laptop"}
}

func TestPairRequestValidation(t *testing.T) {
	good := testPairRequest()
	for _, server := range []string{"https://taskto.example", "https://taskto.example/", "https://taskto.example:8443", "http://127.0.0.1:8080", "http://[::1]:8080", "http://localhost:8080"} {
		r := good
		r.Server = server
		if err := r.validate(); err != nil {
			t.Errorf("%s refused: %v", server, err)
		}
	}
	for _, server := range []string{"", "http://taskto.example", "http://10.0.0.5", "ftp://taskto.example", "https://user:pass@taskto.example", "https://taskto.example?x=1", "https://taskto.example?", "https://taskto.example#f", "https://taskto.example/app", "https:///path", "https://:443", "taskto.example", "https:taskto.example", "http://127.0.0.1.example.com"} {
		r := good
		r.Server = server
		if err := r.validate(); err == nil {
			t.Errorf("%q accepted", server)
		}
	}
	for _, code := range []string{"", strings.ToLower(good.Code), good.Code + "A", good.Code[:38], strings.Replace(good.Code, "-", "_", 1), strings.Replace(good.Code, "A", "1", 1), strings.Replace(good.Code, "A", "8", 1), strings.Replace(good.Code, "-", "", 1) + "-"} {
		r := good
		r.Code = code
		if err := r.validate(); err == nil {
			t.Errorf("code %q accepted", code)
		}
	}
	for _, name := range []string{"", " padded", "padded ", "line\nbreak", "tab\there", "bell\a", "\xff\xfe", strings.Repeat("a", pairNameLimit+1)} {
		r := good
		r.Name = name
		if err := r.validate(); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	long := good
	long.Name = strings.Repeat("é", pairNameLimit/2)
	if err := long.validate(); err != nil {
		t.Errorf("name at the limit refused: %v", err)
	}
}

func TestPairRequestDecodeIsStrict(t *testing.T) {
	body, err := encodePairRequest(testPairRequest())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodePairRequest(body); err != nil || got != testPairRequest() {
		t.Fatalf("round trip: %v %v", got, err)
	}
	for name, bad := range map[string][]byte{
		"unknown field": []byte(`{"server":"https://a.example","code":"` + testPairCode() + `","name":"x","extra":1}`),
		"trailing":      append(append([]byte{}, body...), []byte(`{}`)...),
		"not json":      []byte("nope"),
		"empty":         nil,
		"oversize":      append(append([]byte{}, body...), bytes.Repeat([]byte(" "), pairRequestLimit)...),
		"null":          []byte("null"),
		"bad code":      []byte(`{"server":"https://a.example","code":"x","name":"x"}`),
	} {
		if _, err := decodePairRequest(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	tooLong := testPairRequest()
	tooLong.Name = strings.Repeat("a", pairNameLimit+1)
	if _, err := encodePairRequest(tooLong); err == nil {
		t.Error("invalid request encoded")
	}
}

func TestPairFramesAreBounded(t *testing.T) {
	var buffer bytes.Buffer
	if err := writePairFrame(&buffer, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if got, err := readPairFrame(&buffer); err != nil || string(got) != "abc" {
		t.Fatalf("%q %v", got, err)
	}
	if err := writePairFrame(&buffer, nil); err == nil {
		t.Error("empty frame written")
	}
	if err := writePairFrame(&buffer, make([]byte, pairRequestLimit+1)); err == nil {
		t.Error("oversized frame written")
	}
	for name, raw := range map[string][]byte{
		"zero length": {0, 0, 0, 0},
		"too long":    append(binary.BigEndian.AppendUint32(nil, pairRequestLimit+1), make([]byte, pairRequestLimit+1)...),
		"huge":        {0xff, 0xff, 0xff, 0xff},
		"short head":  {0, 0},
		"short body":  append(binary.BigEndian.AppendUint32(nil, 10), 'a'),
	} {
		reader := bytes.NewReader(raw)
		if _, err := readPairFrame(reader); err == nil {
			t.Errorf("%s accepted", name)
		}
		if name == "too long" && reader.Len() != pairRequestLimit+1 {
			t.Errorf("the body of an oversized frame was read: %d bytes left", reader.Len())
		}
	}
}

func TestPairRepliesCarryOnlyAStatusAndAPhrase(t *testing.T) {
	for _, status := range []pairStatus{pairRefused, pairAlreadyPaired, pairBusy, pairNotRunning, pairFailed} {
		raw, err := encodePairReply(status, "")
		if err != nil {
			t.Fatal(err)
		}
		if got, phrase, err := readPairReply(bytes.NewReader(raw)); err != nil || got != status || phrase != "" {
			t.Fatalf("%d: %v %q %v", status, got, phrase, err)
		}
	}
	raw, err := encodePairReply(pairPaired, "amber moon river")
	if err != nil {
		t.Fatal(err)
	}
	if got, phrase, err := readPairReply(bytes.NewReader(raw)); err != nil || got != pairPaired || phrase != "amber moon river" {
		t.Fatalf("%v %q %v", got, phrase, err)
	}
	for _, phrase := range []string{"", "amber moon", "amber moon river dawn", "Amber moon river", "amber moon r1ver", "amber  moon river", "amber moon river\n", "\x1b[2Jamber moon river", "one two three", strings.Repeat("a", 43) + " moon river", "amber\nmoon river"} {
		if _, err := encodePairReply(pairPaired, phrase); err == nil {
			t.Errorf("phrase %q encoded", phrase)
		}
	}
	if _, err := encodePairReply(pairRefused, "amber moon river"); err == nil {
		t.Error("a refusal carried a phrase")
	}
	if _, err := encodePairReply(pairFailed+1, ""); err == nil {
		t.Error("unknown status encoded")
	}
	for name, raw := range map[string][]byte{
		"unknown status":     {9, 0},
		"ok without phrase":  {0, 0},
		"refusal and phrase": append([]byte{1, 16}, "amber moon river!"[:16]...),
		"bad phrase":         append([]byte{0, 5}, "ab\ncd"...),
		"short":              {0, 5, 'a'},
		"empty":              {},
	} {
		if _, _, err := readPairReply(bytes.NewReader(raw)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestPairRequestRefusesAnEmptyFragmentInTheServerURL(t *testing.T) {
	for _, server := range []string{"https://taskto.example#", "https://taskto.example/#", "http://127.0.0.1:8080#"} {
		r := testPairRequest()
		r.Server = server
		if err := r.validate(); err == nil {
			t.Errorf("%q accepted", server)
		}
	}
}

func TestPairRequestDecodeRefusesInvalidUTF8AnywhereInTheBody(t *testing.T) {
	head := `{"server":"https://a.example","code":"` + testPairCode() + `",`
	for name, body := range map[string][]byte{
		"invalid byte":        []byte(head + `"name":"x` + "\xff" + `"}`),
		"truncated rune":      []byte(head + `"name":"x` + "\xe2\x82" + `"}`),
		"before a valid name": []byte(head + `"name":"x` + "\xff" + `","name":"laptop"}`),
		"after the object":    []byte(head + `"name":"laptop"}` + "\xff"),
	} {
		if got, err := decodePairRequest(body); err == nil {
			t.Errorf("%s accepted as %q", name, got.Name)
		}
	}
}

func TestPairRequestKeepsAPrintableReplacementCharacterInAName(t *testing.T) {
	r := testPairRequest()
	r.Name = "desk \ufffd one"
	body, err := encodePairRequest(r)
	if err != nil {
		t.Fatalf("a valid printable name was refused: %v", err)
	}
	if got, err := decodePairRequest(body); err != nil || got != r {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestPairFrameHeaderWithoutABodyIsNotACleanEnd(t *testing.T) {
	if _, err := readPairFrame(bytes.NewReader(nil)); !errors.Is(err, io.EOF) {
		t.Errorf("an empty stream is a clean end: %v", err)
	}
	if _, err := readPairFrame(bytes.NewReader(binary.BigEndian.AppendUint32(nil, 9))); !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		t.Errorf("a header followed by the end of the stream: %v", err)
	}
}

func TestAnAddressTheGateCouldNotKeepIsRefusedBeforeTheCodeIsSpent(t *testing.T) {
	prefix := "https://taskto.example:"
	longest := gateRecordLimit - pairCredentialLength - 2 - gateRecordAccountBytes
	padded := func(length int) string {
		return prefix + strings.Repeat("0", length-len(prefix)-len("443")) + "443"
	}
	fits := testPairRequest()
	fits.Server = padded(longest)
	if err := fits.validate(); err != nil {
		t.Fatalf("the longest address that fits a record was refused: %v", err)
	}
	record := gateRecord{credential: testCredential(), server: fits.Server, account: cliowner.Account{User: 1<<63 - 1, Identity: testAccount.Identity}}
	if _, err := parseGateRecord([]byte(record.encode())); err != nil {
		t.Fatalf("an accepted address made a record the gate refuses: %v", err)
	}
	for _, length := range []int{longest + 1, 1100, pairRequestLimit - 200} {
		r := testPairRequest()
		r.Server = padded(length)
		if err := r.validate(); err == nil {
			t.Errorf("an address of %d bytes was accepted", length)
		}
		if _, err := encodePairRequest(r); err == nil {
			t.Errorf("a request with an address of %d bytes was encoded", length)
		}
	}
}
