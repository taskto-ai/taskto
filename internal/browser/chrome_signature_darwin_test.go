package browser

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func withSignatureCheck(t *testing.T) {
	t.Helper()
	saved := chromeSignature
	chromeSignature = googleSignedChrome
	t.Cleanup(func() { chromeSignature = saved })
}

func TestOnlyAnApplicationsMainExecutableHasASignatureToCheck(t *testing.T) {
	for path, want := range map[string]string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome": "/Applications/Google Chrome.app",
		"/Users/a/Applications/Chromium.app/Contents/MacOS/Chromium":   "/Users/a/Applications/Chromium.app",
		"/tmp/chrome":                              "",
		"/Applications/X.app/Contents/MacOS/":      "",
		"/Applications/X.app/Contents/MacOS/a/b":   "",
		"/.app/Contents/MacOS/x":                   "",
		"X.app/Contents/MacOS/x":                   "",
		"/Applications/X.app/Contents/Resources/x": "",
		"/Applications/X.app/Contents/MacOS/x\ny":  "",
	} {
		app, ok := enclosingApplication(path)
		if app != want || ok != (want != "") {
			t.Errorf("%q: %q, %v", path, app, ok)
		}
	}
}

func TestChromeIsRefusedUnlessGoogleSignsItsApplication(t *testing.T) {
	withSignatureCheck(t)
	var asked []string
	saved := codesignVerify
	t.Cleanup(func() { codesignVerify = saved })
	for _, signed := range []bool{true, false} {
		codesignVerify = func(app string) error {
			asked = append(asked, app)
			if signed {
				return nil
			}
			return errors.New("not signed")
		}
		app := filepath.Join(t.TempDir(), "Chrome.app")
		bin := filepath.Join(app, "Contents", "MacOS", "Chrome")
		if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		real, _ := filepath.EvalSymlinks(bin)
		_, err := trustedChrome(real)
		if signed && err != nil {
			t.Errorf("a signed application was refused: %v", err)
		}
		if !signed && ChromeDetail(err) != ChromeNotSigned {
			t.Errorf("an unsigned application: %v", err)
		}
	}
	if len(asked) != 2 || filepath.Base(asked[0]) != "Chrome.app" {
		t.Errorf("codesign was asked about %v", asked)
	}
	plain := filepath.Join(t.TempDir(), "chrome")
	if err := os.WriteFile(plain, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(plain)
	before := len(asked)
	if _, err := trustedChrome(real); ChromeDetail(err) != ChromeNotSigned || len(asked) != before {
		t.Errorf("a program outside an application: %v, %d asks", err, len(asked)-before)
	}
}

func TestACopyOfAnotherSignedApplicationIsNotChrome(t *testing.T) {
	calc := "/System/Applications/Calculator.app/Contents/MacOS/Calculator"
	if _, err := os.Stat(calc); err != nil {
		t.Skip("this Mac has no Calculator to stand in for another signer")
	}
	if err := googleSignedChrome(calc); err == nil {
		t.Fatal("Apple's application was taken for Google's")
	}
}

func TestTheInstalledGoogleChromePassesTheSignatureCheck(t *testing.T) {
	bin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(bin); err != nil {
		t.Skip("Google Chrome is not installed here")
	}
	withSignatureCheck(t)
	if _, err := trustedChrome(bin); err != nil {
		t.Fatalf("the installed Chrome was refused: %v", err)
	}
}
