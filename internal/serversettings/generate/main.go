package main

import (
	"fmt"
	"os"

	"taskto.ai/taskto/internal/serversettings"
)

func main() {
	out, err := serversettings.Render()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(serversettings.Output, out, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
