package shellterm

import "syscall"

func confine() error { return nil }

func dieWithParent(*syscall.SysProcAttr) {}
