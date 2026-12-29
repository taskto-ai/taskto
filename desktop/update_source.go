//go:build !updatetest

package main

import "taskto.ai/taskto/internal/nodes/update"

func updateSource(string) (update.Source, error) { return update.NewSource() }

func updatePace(string) pace {
	return pace{first: updateFirstCheck, every: updateEvery, again: updateAgain, idle: updateIdleEvery}
}

func failOnPurpose() {}

func holdsBack() bool { return false }

func quitWhenTold(string, func()) {}
