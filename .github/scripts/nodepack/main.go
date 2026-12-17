package main

import (
	"fmt"
	"os"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

func main() {
	if err := update.RunPack(os.Args[1:], os.Stdout, os.Stderr, os.Getenv, time.Now); err != nil {
		fmt.Fprintln(os.Stderr, "::error::"+err.Error())
		os.Exit(1)
	}
}
