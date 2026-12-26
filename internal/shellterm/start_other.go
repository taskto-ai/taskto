//go:build !linux && !darwin && !windows

package shellterm

import (
	"context"
	"io/fs"
	"os"

	"taskto.ai/taskto/internal/ptyio"
)

func (*Engine) start(context.Context, string, *os.File, Command, ptyio.Size) (*process, error) {
	return nil, ptyio.ErrUnsupported
}

func ordinaryUser() error { return ptyio.ErrUnsupported }

func (Config) checkSystem() error { return nil }

func Sweep(string) error { return nil }

func Live(string) (int, error) { return 0, nil }

func ownedBySelf(_ *os.Root, _ fs.FileInfo) bool { return false }

func LookupAccount(context.Context) (Account, error) { return Account{}, ptyio.ErrUnsupported }

func RunHelper() int { return 2 }
