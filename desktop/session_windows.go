package main

import "golang.org/x/sys/windows"

const systemShutsDown = 0x2000

var systemMetrics = windows.NewLazySystemDLL("user32.dll").NewProc("GetSystemMetrics")

func sessionEnds() bool {
	ends, _, _ := systemMetrics.Call(systemShutsDown)
	return ends != 0
}
