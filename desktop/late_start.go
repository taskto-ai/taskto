package main

import (
	"context"
	"log"
	"os"
	"os/exec"
	"sync"

	"taskto.ai/taskto/internal/nodes/update"
)

type lateStart struct {
	mu     sync.Mutex
	ending bool
	asked  bool
	link   string
}

func (l *lateStart) begin() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ending = true
}

func (l *lateStart) takes(args []string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.ending {
		return false
	}
	l.asked = true
	if link := linkArgument(args); link != "" {
		l.link = link
	}
	return true
}

func (l *lateStart) again(start func(link string) error) {
	l.mu.Lock()
	asked, link := l.asked, l.link
	l.asked = false
	l.mu.Unlock()
	if !asked {
		return
	}
	if err := start(link); err != nil {
		log.Printf("the start asked for while the app was quitting: %v", err)
	}
}

func startsAgain(at place, self, client string) func(link string) error {
	return func(link string) error {
		program, args := commandAgain(at, self, client, link)
		cmd := exec.CommandContext(context.Background(), program, args...)
		cmd.Env, cmd.Stdout, cmd.Stderr = cleanEnvironment(os.Environ()), os.Stdout, os.Stderr
		detach(cmd)
		return startDetached(cmd)
	}
}

func commandAgain(at place, self, client, link string) (string, []string) {
	program, args := startCommand(at, self)
	if at.kind == "" {
		args = append(args, "-taskto", client)
	}
	switch {
	case link == "":
		return program, args
	case at.kind == update.AppDmg:
		return program, append(args, link)
	}
	return program, append(args, "--", link)
}
