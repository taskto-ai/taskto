package main

import (
	"os"
	"os/signal"
	"syscall"
)

var build = ""

func main() {
	if build == "" || len(os.Args) != 3 || os.Args[1] != "node" || (os.Args[2] != "supervise" && os.Args[2] != "run") {
		os.Exit(2)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	<-stop
}
