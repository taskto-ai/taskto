package cliworker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

func (c WindowsNode) program(cli CLI) string {
	return map[CLI]string{Claude: c.Program, Codex: c.Codex, Grok: c.Grok}[cli]
}

func (c WindowsNode) Installed(cli CLI) bool {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	bin := c.program(cli)
	return err == nil && bin != "" && winsec.WithProgram(bin, owner, func() error { return nil }) == nil
}

func windowsWorkName(a cliowner.Account) string {
	key := sha256.Sum256([]byte(strconv.FormatInt(a.User, 10) + "/" + a.Identity))
	return hex.EncodeToString(key[:])
}

func (c WindowsNode) SignedIn(ctx context.Context, a cliowner.Account, cli CLI, number int) (bool, error) {
	token := windows.GetCurrentProcessToken()
	if !a.Valid() || !cli.OnComputer() || number < 1 || number > MaxSignInAccount || privcheck.Ordinary(token) != nil {
		return false, ErrUnavailable
	}
	owner, err := winsec.UserSID(token)
	if err != nil {
		return false, ErrNodeState
	}
	d := &windowsWork{WindowsNode: c, policy: winsec.Private{Owner: owner}, root: c.State}
	d.State = filepath.Join(c.State, "work", windowsWorkName(a))
	if err := d.policy.CheckDir(d.State); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	slot := numberedSlot(number)
	if exists, err := d.slotExists(cli, slot); err != nil || !exists {
		return false, err
	}
	if cli == Grok {
		return d.credentialsExist(cli, slot)
	}
	command, err := d.cliCommand(cli, slot, c.program(cli), statusCommand(cli))
	if err != nil {
		return false, err
	}
	defer func() { _ = d.policy.RemoveWork(command.Temp, true) }()
	var out bytes.Buffer
	err = command.Exchange(ctx, func(_ context.Context, send io.Writer, receive io.Reader) error {
		if closer, ok := send.(io.Closer); ok {
			_ = closer.Close()
		}
		_, err := io.Copy(&limitedWriter{w: &out, n: 64 << 10}, receive)
		return err
	})
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	st, err := readStatus(cli, out.Bytes(), nil, err)
	return st.LoggedIn, err
}
