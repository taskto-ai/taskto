//go:build dbguard

package dbguard

import "sync/atomic"

var announced atomic.Pointer[func()]

func OnWillConnect(f func()) { announced.Store(&f) }

func WillConnect() {
	if f := announced.Load(); f != nil {
		(*f)()
	}
}
