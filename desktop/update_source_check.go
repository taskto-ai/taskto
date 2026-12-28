//go:build updatetest

package main

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/nodes/update"
)

const updateTestMark = "taskto-desktop update test build, never released"

var testFault string

type updateTest struct {
	Base        string `json:"base"`
	Certificate []byte `json:"certificate"`
	Key         []byte `json:"key"`
	Hide        bool   `json:"hide"`
	Patient     bool   `json:"patient"`
}

func readUpdateTest(data string) (updateTest, error) {
	var t updateTest
	raw, err := os.ReadFile(filepath.Join(data, "update-test.json"))
	if err != nil {
		return t, err
	}
	return t, json.Unmarshal(raw, &t)
}

func updateSource(data string) (update.Source, error) {
	log.Print(updateTestMark)
	t, err := readUpdateTest(data)
	if err != nil {
		return update.Source{}, err
	}
	base, err := url.Parse(t.Base)
	if err != nil {
		return update.Source{}, err
	}
	trusted := x509.NewCertPool()
	if !trusted.AppendCertsFromPEM(t.Certificate) || len(t.Key) != ed25519.PublicKeySize {
		return update.Source{}, errors.New("the test's certificate or key is not valid")
	}
	return update.Source{
		Base:   t.Base,
		Client: &http.Client{Timeout: time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trusted, MinVersion: tls.VersionTLS13}}},
		Keys:   []ed25519.PublicKey{t.Key},
		Hosts:  []string{base.Host},
		Target: update.Target{OS: runtime.GOOS, Arch: runtime.GOARCH},
		Now:    time.Now,
	}, nil
}

func updatePace(data string) pace {
	t, err := readUpdateTest(data)
	found := pace{first: time.Second, every: 5 * time.Second, again: 5 * time.Second, idle: time.Second, hide: err == nil && t.Hide}
	found.patient = t.Patient
	return found
}

func failOnPurpose() {
	if testFault == "crash" {
		log.Print("update: this build fails on purpose")
		os.Exit(3)
	}
}

func holdsBack() bool { return testFault == "hang" }

func quitWhenTold(data string, quit func()) {
	go func() {
		var alive io.Closer
		for ; ; time.Sleep(200 * time.Millisecond) {
			if alive == nil {
				if lock, err := lockfile.Lock(filepath.Join(data, "update-test-alive")); err == nil {
					alive = lock
				}
			}
			if os.Remove(filepath.Join(data, "update-test-quit")) == nil {
				quit()
			}
		}
	}()
}
