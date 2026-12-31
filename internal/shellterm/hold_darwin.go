package shellterm

import "os"

func holdOutput(tty *os.File) (release func()) {
	return func() { _ = tty.Close() }
}
