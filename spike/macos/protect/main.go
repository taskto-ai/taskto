package main

import (
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

const (
	sysPtrace   = 26
	sysCsops    = 169
	ptDenyAtt   = 31
	ptAttach    = 10
	csOpsStatus = 0
	csValid     = 0x00000001
	csAdhoc     = 0x00000002
	csGetTask   = 0x00000004
	csHard      = 0x00000100
	csKill      = 0x00000200
	csRuntime   = 0x00010000
	csLinker    = 0x00020000
	csSigned    = 0x20000000
)

func csops(pid int) (uint32, error) {
	var status uint32
	_, _, e := syscall.Syscall6(sysCsops, uintptr(pid), csOpsStatus, uintptr(unsafe.Pointer(&status)), 4, 0, 0)
	if e != 0 {
		return 0, e
	}
	return status, nil
}

func flags(label string, pid int) {
	s, err := csops(pid)
	if err != nil {
		fmt.Printf("RESULT csops %s: ERR %v\n", label, err)
		return
	}
	fmt.Printf("RESULT csops %s: status=0x%x valid=%v signed=%v adhoc=%v linker-signed=%v hard=%v kill=%v RUNTIME=%v GET-TASK-ALLOW=%v\n", label, s, s&csValid != 0, s&csSigned != 0, s&csAdhoc != 0, s&csLinker != 0, s&csHard != 0, s&csKill != 0, s&csRuntime != 0, s&csGetTask != 0)
}

func main() {
	switch os.Args[1] {
	case "status":
		flags("self", os.Getpid())
	case "deny":
		flags("self", os.Getpid())
		_, _, e := syscall.Syscall6(sysPtrace, ptDenyAtt, 0, 0, 0, 0, 0)
		fmt.Printf("RESULT PT_DENY_ATTACH: errno=%v\n", e)
		fmt.Println("READY", os.Getpid())
		os.Stdout.Sync()
		time.Sleep(10 * time.Minute)
	case "csops":
		var pid int
		fmt.Sscan(os.Args[2], &pid)
		flags(fmt.Sprintf("pid %d", pid), pid)
	}
}
