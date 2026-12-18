package browser

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	codesignProgram     = "/usr/bin/codesign"
	codesignLimit       = 3 * time.Minute
	googleTeamID        = "EQHXZ8M8AV"
	googleRequirement   = `-R=anchor apple generic and certificate leaf[subject.OU] = "` + googleTeamID + `"`
	appExecutableMarker = ".app/Contents/MacOS/"
)

var errNotGoogleSigned = errors.New("not an application signed by Google")

var codesignVerify = func(app string) error {
	ctx, cancel := context.WithTimeout(context.Background(), codesignLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, codesignProgram, "--verify", "--deep", googleRequirement, app)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.Dir = string(filepath.Separator)
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

func enclosingApplication(executable string) (string, bool) {
	i := strings.LastIndex(executable, appExecutableMarker)
	if !filepath.IsAbs(executable) || i <= 0 || executable[i-1] == '/' {
		return "", false
	}
	app := executable[:i+len(".app")]
	rest := executable[i+len(appExecutableMarker):]
	if rest == "" || strings.Contains(rest, "/") || strings.ContainsAny(executable, "\x00\n") {
		return "", false
	}
	return app, true
}

func googleSignedChrome(executable string) error {
	app, ok := enclosingApplication(executable)
	if !ok {
		return errNotGoogleSigned
	}
	if err := codesignVerify(app); err != nil {
		return errNotGoogleSigned
	}
	return nil
}

func init() {
	chromeSignature = googleSignedChrome
	chromeVerifyAllowance = codesignLimit
}
