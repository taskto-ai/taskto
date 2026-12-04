//go:build linux

package cliworker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/homewire"
)

const hostChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_"

const (
	routeHeadLimit     = 8 << 10
	routeRequestLimit  = 4 << 10
	routeMaxSocketPath = 107
)

type routeRequest struct {
	Socket string `json:"socket"`
	Secret string `json:"secret"`
}

type routeAuthorizer interface {
	authorize(conn *net.TCPConn, group int) error
}

type routeServer struct {
	socket        string
	secret        [homewire.SecretSize]byte
	peers         routeAuthorizer
	group         int
	slots         chan struct{}
	headTimeout   time.Duration
	statusTimeout time.Duration
	idle          time.Duration
}

func newRouteServer(socket string, secret [homewire.SecretSize]byte, peers routeAuthorizer, group int) *routeServer {
	return &routeServer{socket: socket, secret: secret, peers: peers, group: group, slots: make(chan struct{}, 64),
		headTimeout: 5 * time.Second, statusTimeout: 25 * time.Second, idle: 5 * time.Minute}
}

func (s *routeServer) serve(ln net.Listener) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		tc, ok := conn.(*net.TCPConn)
		if !ok {
			conn.Close()
			continue
		}
		select {
		case s.slots <- struct{}{}:
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-s.slots }()
				s.handle(tc)
			}()
		default:
			conn.Close()
		}
	}
}

type routeHead struct {
	host    string
	port    int
	connect bool
}

func (s *routeServer) handle(conn *net.TCPConn) {
	defer conn.Close()
	head, ok := s.readHead(conn)
	if !ok {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	if !head.connect {
		s.reply(conn, homewire.StatusRefused)
		return
	}
	upstream, status := s.connect(head.host, head.port)
	if upstream == nil {
		s.reply(conn, status)
		return
	}
	defer upstream.Close()
	if !s.reply(conn, status) {
		return
	}
	pipe(&idleConn{conn, s.idle}, &idleConn{upstream, s.idle})
}

func (s *routeServer) readHead(conn *net.TCPConn) (routeHead, bool) {
	_ = conn.SetDeadline(time.Now().Add(s.headTimeout))
	br := bufio.NewReaderSize(&io.LimitedReader{R: conn, N: routeHeadLimit}, routeHeadLimit)
	req, err := http.ReadRequest(br)
	if err != nil || br.Buffered() != 0 || len(req.TransferEncoding) != 0 || len(req.Header["Content-Length"]) != 0 || len(req.Header["Upgrade"]) != 0 {
		return routeHead{}, false
	}
	if s.peers.authorize(conn, s.group) != nil {
		return routeHead{}, false
	}
	if req.Method != http.MethodConnect {
		return routeHead{}, true
	}
	host, port, ok := parseAuthority(req.RequestURI)
	return routeHead{host: host, port: port, connect: true}, ok
}

type halfConn interface {
	net.Conn
	CloseWrite() error
}

type idleConn struct {
	halfConn
	idle time.Duration
}

func (c *idleConn) Read(p []byte) (int, error) {
	_ = c.SetDeadline(time.Now().Add(c.idle))
	return c.halfConn.Read(p)
}

func (c *idleConn) Write(p []byte) (int, error) {
	_ = c.SetDeadline(time.Now().Add(c.idle))
	return c.halfConn.Write(p)
}

func parseAuthority(target string) (string, int, bool) {
	host, portText, err := net.SplitHostPort(target)
	port, perr := strconv.ParseUint(portText, 10, 16)
	if err != nil || perr != nil || port == 0 || host == "" || len(host) > homewire.MaxHost {
		return "", 0, false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.String(), int(port), ip.Zone() == ""
	}
	for _, c := range host {
		if !strings.ContainsRune(hostChars, c) {
			return "", 0, false
		}
	}
	return host, int(port), true
}

func (s *routeServer) connect(host string, port int) (halfConn, byte) {
	preface, err := homewire.AppendPreface(nil, s.secret, host, port)
	if err != nil {
		return nil, homewire.StatusFailed
	}
	dialed, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(context.Background(), "unix", s.socket)
	conn, ok := dialed.(*net.UnixConn)
	if err != nil || !ok {
		return nil, homewire.StatusFailed
	}
	_ = conn.SetDeadline(time.Now().Add(s.statusTimeout))
	status := [1]byte{homewire.StatusFailed}
	if _, err := conn.Write(preface); err == nil {
		_, _ = io.ReadFull(conn, status[:])
	}
	if status[0] != homewire.StatusOK {
		conn.Close()
		return nil, status[0]
	}
	return conn, status[0]
}

func (s *routeServer) reply(conn net.Conn, status byte) bool {
	line := "HTTP/1.1 502 Bad Gateway\r\n"
	switch status {
	case homewire.StatusOK:
		line = "HTTP/1.1 200 Connection Established\r\n"
	case homewire.StatusOff, homewire.StatusRefused:
		line = "HTTP/1.1 403 Forbidden\r\n"
	case homewire.StatusBusy:
		line = "HTTP/1.1 503 Service Unavailable\r\n"
	}
	if status != homewire.StatusOK {
		line += "Content-Length: 0\r\nConnection: close\r\n"
	}
	_, err := io.WriteString(conn, line+"\r\n")
	return err == nil
}

func pipe(a, b halfConn) {
	var wg sync.WaitGroup
	copyHalf := func(dst, src halfConn) {
		defer wg.Done()
		if _, err := io.Copy(dst, src); err != nil {
			a.Close()
			b.Close()
			return
		}
		_ = dst.CloseWrite()
	}
	wg.Add(2)
	go copyHalf(a, b)
	go copyHalf(b, a)
	wg.Wait()
}

func RunRoute() int {
	if err := runRoute(); err != nil {
		_, _ = io.WriteString(os.Stderr, "cli-helper: route: "+err.Error()+"\n")
		return 2
	}
	return 0
}

func protectRoute() error {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return errors.New("can't protect itself")
	}
	if os.Getuid() == 0 || os.Geteuid() == 0 {
		return errors.New("refused to run as root")
	}
	if _, _, errno := syscall.AllThreadsSyscall(unix.SYS_PRCTL, unix.PR_SET_NO_NEW_PRIVS, 1, 0); errno != 0 {
		return errors.New("can't protect itself")
	}
	return nil
}

func runRoute() error {
	if err := protectRoute(); err != nil {
		return err
	}
	if _, err := io.WriteString(os.Stdout, routeReady); err != nil {
		return errors.New("can't tell it is ready")
	}
	if err := closeFd(1); err != nil {
		return errors.New("can't close its output")
	}
	line, err := readLine(os.Stdin, routeRequestLimit)
	if err != nil {
		return errors.New("no request")
	}
	socket, key, err := decodeRouteRequest(line)
	clear(line)
	if err != nil {
		return err
	}
	if err := closeFd(0); err != nil {
		return errors.New("can't close its input")
	}
	ln, err := net.FileListener(os.NewFile(3, "listener"))
	if err != nil {
		return errors.New("no listener")
	}
	defer ln.Close()
	return newRouteServer(socket, key, routePeers{proc: "/proc", uid: os.Getuid()}, syscall.Getpgrp()).run(ln, os.NewFile(4, "group"), os.NewFile(5, "ack"))
}

func decodeRouteRequest(line []byte) (string, [homewire.SecretSize]byte, error) {
	var key [homewire.SecretSize]byte
	var req routeRequest
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		return "", key, errors.New("bad request")
	}
	secret, err := base64.StdEncoding.Strict().DecodeString(req.Secret)
	if err != nil || len(secret) != homewire.SecretSize || !filepath.IsAbs(req.Socket) || len(req.Socket) > routeMaxSocketPath {
		return "", key, errors.New("bad request")
	}
	copy(key[:], secret)
	clear(secret)
	return req.Socket, key, nil
}

func (s *routeServer) run(ln net.Listener, groupIn io.Reader, ack io.Writer) error {
	if err := s.selfTest(ln); err != nil {
		return errors.New("can't tell who connects")
	}
	group, err := readGroup(groupIn)
	if err != nil {
		return errors.New("no process group")
	}
	s.group = group
	if _, err := io.WriteString(ack, "ok\n"); err != nil {
		return errors.New("can't confirm")
	}
	s.serve(ln)
	return nil
}

func readGroup(r io.Reader) (int, error) {
	var n int
	if _, err := fmt.Fscanf(io.LimitReader(r, 12), "%d\n", &n); err != nil || n <= 1 {
		return 0, errors.New("bad group")
	}
	return n, nil
}

func (s *routeServer) selfTest(ln net.Listener) error {
	client, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(context.Background(), "tcp4", ln.Addr().String())
	if err != nil {
		return err
	}
	defer client.Close()
	c, err := ln.Accept()
	if err != nil {
		return err
	}
	defer c.Close()
	tc, ok := c.(*net.TCPConn)
	if !ok {
		return errRoutePeer
	}
	return s.peers.authorize(tc, s.group)
}
