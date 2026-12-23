//go:build !linux && !darwin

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

func ownedBySelf(fs.FileInfo) bool { return false }

func LookupAccount(context.Context) (Account, error) { return Account{}, ptyio.ErrUnsupported }

func RunHelper() int { return 2 }
