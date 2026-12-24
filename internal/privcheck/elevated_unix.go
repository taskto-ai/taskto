//go:build !windows

package privcheck

import "os"

func Elevated() bool { return elevatedIDs(os.Getuid(), os.Geteuid()) }

func elevatedIDs(uid, euid int) bool { return uid == 0 || euid == 0 || uid != euid }
