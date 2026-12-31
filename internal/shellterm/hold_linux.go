package shellterm

import "os"

func holdOutput(tty *os.File) (release func()) {
	_ = tty.Close()
	return func() {}
}
