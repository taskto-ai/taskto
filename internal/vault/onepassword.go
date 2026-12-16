package vault

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"taskto.ai/taskto/internal/integrations"
)

type resolver func(context.Context, integrations.Secret, integrations.Secret) integrations.Secret

var (
	accountPattern   = regexp.MustCompile(`^ops_[a-zA-Z0-9_+/=-]{16,}$`)
	referencePattern = regexp.MustCompile(`^op://[a-zA-Z0-9_-]{1,128}/[a-zA-Z0-9_-]{1,128}/([a-zA-Z0-9_-]{1,128}/)?[a-zA-Z0-9_-]{1,128}$`)
	providerSlots    = make(chan struct{}, 4)
)

func validReference(token, ref string) bool {
	return len(token) <= 16<<10 && accountPattern.MatchString(token) && referencePattern.MatchString(ref) && !strings.Contains(ref, token)
}

func resolve(ctx context.Context, read resolver, token, ref integrations.Secret) integrations.Secret {
	if read == nil || !validReference(token.Reveal(), ref.Reveal()) || ctx.Err() != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	select {
	case providerSlots <- struct{}{}:
		defer func() { <-providerSlots }()
	default:
		return ""
	}
	result := read(ctx, token, ref)
	if ctx.Err() != nil || !headerValue(result.Reveal()) || strings.Contains(result.Reveal(), token.Reveal()) || accountPattern.MatchString(result.Reveal()) {
		return ""
	}
	return result
}

type boundedOutput struct{ data []byte }

func (o *boundedOutput) Write(b []byte) (int, error) {
	if len(o.data)+len(b) > 16<<10 {
		return 0, errors.New("oversized provider response")
	}
	o.data = append(o.data, b...)
	return len(b), nil
}

func onePassword(ctx context.Context, token, ref integrations.Secret) integrations.Secret {
	const binary = "/usr/local/libexec/taskto/op"
	info, err := os.Lstat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return ""
	}
	dir, err := os.MkdirTemp("", "taskto-op-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, binary, "inject")
	prepareProvider(cmd, dir, token, ref)
	return readProvider(cmd, ref)
}

func prepareProvider(cmd *exec.Cmd, dir string, token, ref integrations.Secret) {
	cmd.Dir = dir
	cmd.Env = []string{
		"HOME=" + dir, "TMPDIR=" + dir, "OP_CONFIG_DIR=" + dir, "OP_CACHE=false",
		"OP_BIOMETRIC_UNLOCK_ENABLED=false", "OP_SERVICE_ACCOUNT_TOKEN=" + token.Reveal(),
	}
	cmd.Stdin = strings.NewReader("{{ " + ref.Reveal() + " }}")
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
}

func readProvider(cmd *exec.Cmd, ref integrations.Secret) integrations.Secret {
	var out boundedOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return ""
	}
	value := bytes.TrimSuffix(out.data, []byte("\n"))
	if bytes.Contains(value, []byte(ref.Reveal())) {
		return ""
	}
	return integrations.Secret(value)
}
