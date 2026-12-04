//go:build unix

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/privcheck"
)

func runTrustServer(args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("cli-worker trust-server", flag.ContinueOnError)
	fs.SetOutput(stderr)
	homes := fs.String("homes", "/homes", "the worker's volume")
	boot := fs.String("boot", "", "the current server's boot, as it logs it and Settings → About shows it")
	installation := fs.String("installation", "", "the current server's installation, to move the volume to it (another data directory); empty: the volume keeps its own")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := cliworker.TrustServer(cliworker.Layout{Root: *homes}, *boot, *installation); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr, "the CLI worker on %s now takes censuses and deletions from the server with boot %s only\n", *homes, *boot)
	return nil
}

var workerImageRoot = "/"

func runCLIWorker(args []string, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "trust-server" {
		return runTrustServer(args[1:], stderr)
	}
	fs := flag.NewFlagSet("cli-worker", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socket := fs.String("socket", "/run/taskto-cli/worker.sock", "the socket the server connects to")
	owner := fs.String("socket-owner", "65532:65532", "uid:gid of the server, the only one who may open the socket")
	homes := fs.String("homes", "/homes", "where each user's directory is (a volume of its own)")
	uidBase := fs.Int("uid-base", 100000, "the first uid: the account with home number H runs as this plus H (docs/cli-workers.md)")
	path := fs.String("path", os.Getenv("PATH"), "PATH for the CLIs and the commands they run")
	unsafe := fs.Bool(privcheck.OverrideFlag, false, "development only: start even if the image has setuid or setgid programs")
	browserIdle := fs.Duration("browser-idle", 5*time.Minute, "how long an agent browser runs unused before it stops")
	browserMax := fs.Int("browser-max", 4, "how many agent browsers may run at once")
	proxySocket := fs.String("proxy-socket", "", "the server's socket for the shared CLI accounts' proxy, relayed to -proxy-listen for the CLIs (empty: no relay)")
	proxyListen := fs.String("proxy-listen", "127.0.0.1:8081", "where the CLIs reach the proxy: the server's -cli-proxy-url")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := checkWorkerSockets(*socket, *proxySocket); err != nil {
		return err
	}
	if err := checkWorkerImage(workerImageRoot, *homes, *unsafe); err != nil {
		return err
	}
	uid, gid, err := parseOwner(*owner)
	if err != nil {
		return err
	}
	bins := map[cliworker.CLI]string{}
	for _, cli := range cliworker.Binaries {
		if p, err := exec.LookPath(string(cli)); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				bins[cli] = abs
			}
		}
	}
	homeSocket := ""
	if *proxySocket != "" {
		homeSocket = filepath.Join(filepath.Dir(*proxySocket), "home.sock")
	}
	w, err := cliworker.New(cliworker.Config{
		Layout:          cliworker.Layout{Root: *homes},
		Bins:            bins,
		Path:            *path,
		Isolation:       &cliworker.Isolation{UIDBase: *uidBase},
		HomeSocket:      homeSocket,
		HomeSocketOwner: uid,
	})
	if err != nil {
		return err
	}
	defer w.Close()

	ln, err := listenOwnerOnly(*socket, uid, gid)
	if err != nil {
		return err
	}
	if *proxySocket != "" {
		if err := prepareProxyDir(filepath.Dir(*proxySocket), uid, gid); err != nil {
			return fmt.Errorf("the proxy's socket directory: %w", err)
		}
		relay, err := new(net.ListenConfig).Listen(context.Background(), "tcp", *proxyListen)
		if err != nil {
			return fmt.Errorf("the proxy's relay: %w", err)
		}
		defer relay.Close()
		go relayProxy(relay, *proxySocket)
		slog.Info("cli worker relays the shared accounts' proxy", "listen", relay.Addr().String(), "socket", *proxySocket)
	}
	browsers := browser.NewManager(browser.Config{
		Host:      w.BrowserHost(browser.FindBins("")),
		Idle:      *browserIdle,
		Max:       *browserMax,
		NoSandbox: true,
		Allow:     w.BrowserAllowed,
		Fence:     w.FenceDeletion,
	})
	defer browsers.Close()
	w.SetBrowsers(browsers)
	mux := http.NewServeMux()
	mux.Handle("/browser/", browser.NewHandler(browsers))
	mux.Handle("/", w.Handler())
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	found := make([]string, 0, len(bins))
	for _, cli := range cliworker.Binaries {
		if bins[cli] != "" {
			found = append(found, string(cli))
		}
	}
	slog.Info("cli worker listening", "socket", *socket, "homes", *homes, "clis", found, "uid_base", *uidBase,
		"browser", browsers.Available(browser.Personal), "testing_browser", browsers.Available(browser.Testing))
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	return nil
}

func checkWorkerImage(root, homes string, override bool) error {
	found, unreadable, more, err := privcheck.SetuidFiles(root, 10, homes, filepath.Join(root, "proc"), filepath.Join(root, "sys"), filepath.Join(root, "dev"))
	if err != nil {
		return fmt.Errorf("checking the image for setuid programs: %w", err)
	}
	var problems []string
	if len(found) > 0 {
		list := strings.Join(found, ", ")
		if more {
			list += " and more"
		}
		problems = append(problems, "the image has setuid or setgid programs ("+list+"); remove the bits, as the Dockerfile does with chmod a-s")
	}
	if len(unreadable) > 0 {
		slog.Warn("cli worker: couldn't check these directories for setuid programs", "dirs", unreadable)
	}
	return privcheck.Enforce("the CLI worker", problems, override)
}

func parseOwner(s string) (int, int, error) {
	u, g, ok := strings.Cut(s, ":")
	uid, err1 := strconv.Atoi(u)
	gid, err2 := strconv.Atoi(g)
	if !ok || err1 != nil || err2 != nil || uid < 0 || gid < 0 {
		return 0, 0, fmt.Errorf("-socket-owner must be uid:gid")
	}
	return uid, gid, nil
}

func listenOwnerOnly(path string, uid, gid int) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o711); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode().Type() != os.ModeSocket {
			return nil, fmt.Errorf("%s exists and isn't a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	old := syscall.Umask(0o177)
	ln, err := new(net.ListenConfig).Listen(context.Background(), "unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	if err := os.Chown(path, uid, gid); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func prepareProxyDir(dir string, uid, gid int) error {
	if err := os.Mkdir(dir, 0o711); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.IsDir() || !ok:
		return fmt.Errorf("%s isn't a directory", dir)
	case int(st.Uid) == uid:
		return nil
	case st.Uid != 0:
		return fmt.Errorf("%s belongs to uid %d, not root or the server's %d", dir, st.Uid, uid)
	}
	if err := os.Chmod(dir, 0o711); err != nil {
		return err
	}
	return os.Chown(dir, uid, gid)
}

func relayProxy(ln net.Listener, socket string) {
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			slog.Warn("cli worker: the proxy's relay", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go relayConn(c, socket)
	}
}

func relayConn(c net.Conn, socket string) {
	defer c.Close()
	d := net.Dialer{Timeout: 5 * time.Second}
	s, err := d.Dial("unix", socket)
	if err != nil {
		slog.Warn("cli worker: the server's proxy isn't there", "socket", socket, "err", err)
		return
	}
	defer s.Close()
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}
	go pipe(s, c)
	go pipe(c, s)
	<-done
	<-done
}
