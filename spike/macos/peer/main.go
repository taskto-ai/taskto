package main

import (
	"fmt"
	"net"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func report(label string, fd int) {
	x, err := unix.GetsockoptXucred(fd, 0, 1)
	if err != nil {
		fmt.Printf("RESULT peercred %s: ERR %v\n", label, err)
	} else {
		fmt.Printf("RESULT peercred %s: version=%d uid=%d ngroups=%d groups=%v\n", label, x.Version, x.Uid, x.Ngroups, x.Groups[:x.Ngroups])
	}
	pid, err := unix.GetsockoptInt(fd, 0, 2)
	if err != nil {
		fmt.Printf("RESULT peerpid %s: ERR %v\n", label, err)
	} else {
		fmt.Printf("RESULT peerpid %s: %d\n", label, pid)
	}
}

func main() {
	fmt.Printf("RESULT self uid=%d pid=%d\n", os.Getuid(), os.Getpid())
	switch os.Args[1] {
	case "pair":
		fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
		if err != nil {
			fmt.Println("FAIL socketpair", err)
			return
		}
		report("socketpair end0", fds[0])
		report("socketpair end1", fds[1])
	case "server":
		path := os.Args[2]
		os.Remove(path)
		l, err := net.Listen("unix", path)
		if err != nil {
			fmt.Println("FAIL listen", err)
			os.Exit(1)
		}
		os.Chmod(path, 0o666)
		fmt.Println("READY")
		c, err := l.Accept()
		if err != nil {
			fmt.Println("FAIL accept", err)
			os.Exit(1)
		}
		raw, _ := c.(*net.UnixConn).SyscallConn()
		raw.Control(func(fd uintptr) { report("accepted (peer open)", int(fd)) })
		buf := make([]byte, 64)
		n, _ := c.Read(buf)
		fmt.Printf("RESULT client says pid %s\n", string(buf[:n]))
		time.Sleep(3 * time.Second)
		raw.Control(func(fd uintptr) { report("accepted (peer closed)", int(fd)) })
	case "client":
		c, err := net.Dial("unix", os.Args[2])
		if err != nil {
			fmt.Println("FAIL dial", err)
			os.Exit(1)
		}
		raw, _ := c.(*net.UnixConn).SyscallConn()
		raw.Control(func(fd uintptr) { report("client side", int(fd)) })
		fmt.Fprintf(c, "%d", os.Getpid())
		time.Sleep(1500 * time.Millisecond)
		c.Close()
	}
}
