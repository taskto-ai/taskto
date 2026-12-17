package main

import "taskto.ai/taskto/internal/nodes"

const rootUpdatesTheProtectedNode = false

func installProtected(login string) error { return nodes.Install(login) }

func updateProtected([]string) (bool, error) { return false, nil }
