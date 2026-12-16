package main

import "errors"

var errProtectedNode = errors.New("the protected install of a paired computer needs Linux for now: run taskto node pair and taskto node serve as yourself, without sudo")

func runProtectedNode([]string) error { return errProtectedNode }
