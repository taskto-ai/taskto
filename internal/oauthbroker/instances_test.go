package oauthbroker

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"taskto.ai/taskto/internal/brokercred"
)

const testInstanceID = "test-instance"

var testSecret = strings.Repeat("k", 20) + strings.Repeat("7", 20)

func testCredential() string { return testInstanceID + "." + testSecret }

func testInstances() *Instances {
	i, err := ParseInstances([]byte(testInstanceID + " " + brokercred.DigestHex(testSecret) + "\n"))
	if err != nil {
		panic(err)
	}
	return i
}

func newRequest(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Header.Set("Authorization", "Bearer "+testCredential())
	return r
}
