package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/serversettings"
)

type relay struct {
	ln net.Listener

	mu     sync.Mutex
	hellos []string
	mails  []string
}

func newRelay(t *testing.T) *relay {
	t.Helper()
	ln, err := new(net.ListenConfig).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &relay{ln: ln}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go r.serve(conn)
		}
	}()
	return r
}

func (r *relay) port() string { return strconv.Itoa(r.ln.Addr().(*net.TCPAddr).Port) }

func (r *relay) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	rd := bufio.NewReader(conn)
	say := func(s string) { _, _ = fmt.Fprintf(conn, "%s\r\n", s) }
	say("220 relay ready")
	var from, to string
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		verb, arg, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			r.mu.Lock()
			r.hellos = append(r.hellos, arg)
			r.mu.Unlock()
			say("250-relay")
			say("250 8BITMIME")
		case "MAIL":
			from = arg
			say("250 ok")
		case "RCPT":
			to = arg
			say("250 ok")
		case "DATA":
			say("354 go on")
			for {
				l, err := rd.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(l, "\r\n") == "." {
					break
				}
			}
			r.mu.Lock()
			r.mails = append(r.mails, from+" "+to)
			r.mu.Unlock()
			say("250 queued")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (r *relay) received() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.mails...)
}

func (r *relay) lastHello() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.hellos) == 0 {
		return ""
	}
	return r.hellos[len(r.hellos)-1]
}

func TestSavedEmailSettingsChangeTheMailerAtOnceAndAreKeptAcrossARestart(t *testing.T) {
	first, second := newRelay(t), newRelay(t)
	dir := t.TempDir()
	logs := captureLog(t)

	addr, stop := runMounted(t, mountedConfig(t, dir, false))
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token")
	}
	me := signUp(t, c, token[1])
	settings := fmt.Sprintf("/api/workspaces/%d/server-settings", me.workspace)
	status := fmt.Sprintf("/api/workspaces/%d/mail", me.workspace)
	test := fmt.Sprintf("/api/workspaces/%d/mail/test", me.workspace)
	change := func(c *mountedClient, pairs ...string) {
		t.Helper()
		var list []map[string]any
		for i := 0; i+1 < len(pairs); i += 2 {
			list = append(list, map[string]any{"name": pairs[i], "value": pairs[i+1]})
		}
		c.expect(http.StatusOK, http.MethodPatch, settings, map[string]any{"changes": list})
	}
	configured := func(c *mountedClient) (bool, string) {
		var s struct {
			Configured bool   `json:"configured"`
			Port       int    `json:"port"`
			Host       string `json:"host"`
		}
		if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodGet, status, nil), &s); err != nil {
			t.Fatal(err)
		}
		return s.Configured, strconv.Itoa(s.Port)
	}

	c.expect(http.StatusConflict, http.MethodPost, test, nil)
	if on, _ := configured(c); on {
		t.Fatal("email is on with nothing set")
	}
	change(c, "smtp_host", "127.0.0.1", "smtp_port", first.port(), "smtp_security", "none", "smtp_from", "taskto@example.org", "public_url", "https://startup.example.org")
	if on, port := configured(c); !on || port != first.port() {
		t.Fatalf("after saving: %v %s", on, port)
	}
	c.expect(http.StatusOK, http.MethodPost, test, nil)
	if got := first.received(); len(got) != 1 || !strings.Contains(got[0], "owner@example.com") {
		t.Fatalf("the first relay got %v", got)
	}
	if first.lastHello() != "localhost" {
		t.Fatalf("the saved address was used before a restart: %q", first.lastHello())
	}

	change(c, "smtp_port", second.port())
	if on, port := configured(c); !on || port != second.port() {
		t.Fatalf("the mailer wasn't rebuilt at once: %v %s", on, port)
	}
	c.expect(http.StatusTooManyRequests, http.MethodPost, test, nil)

	if err := stop(); err != nil {
		t.Fatal(err)
	}
	addr, stop = runMounted(t, mountedConfig(t, dir, false))
	c = newMountedClient(t, addr)
	c.expect(http.StatusOK, http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": mountedPassword})
	if on, port := configured(c); !on || port != second.port() {
		t.Fatalf("after a restart: %v %s", on, port)
	}
	c.expect(http.StatusOK, http.MethodPost, test, nil)
	if got := second.received(); len(got) != 1 {
		t.Fatalf("the second relay got %v after the restart", got)
	}
	if len(first.received()) != 1 {
		t.Fatalf("the first relay got %v: a saved change didn't replace it", first.received())
	}
	if second.lastHello() != "startup.example.org" {
		t.Fatalf("the hello after the restart: %q", second.lastHello())
	}

	change(c, "public_url", "https://changed.example.org", "smtp_from", "other@example.org")
	var list struct {
		Settings []struct {
			Name           string `json:"name"`
			PendingRestart bool   `json:"pending_restart"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodGet, settings, nil), &list); err != nil {
		t.Fatal(err)
	}
	for _, s := range list.Settings {
		if s.Name == "public_url" && !s.PendingRestart {
			t.Fatal("a saved address that waits for a restart isn't marked")
		}
		if s.Name == "smtp_from" && s.PendingRestart {
			t.Fatal("a live setting waits for a restart")
		}
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestARebuiltMailerSaysHelloWithTheAddressTheServerStartedWith(t *testing.T) {
	r := newRelay(t)
	svc := newMailerForTest()
	prepare := mailPreparer(svc, "", helloName("https://startup.example.org"))
	port, err := strconv.Atoi(r.port())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPSecurity, cfg.SMTPFrom = "127.0.0.1", port, "none", "taskto@example.org"
	cfg.PublicURL = "https://saved-for-the-next-start.example.org"
	install, err := prepare(serversettings.Resolved{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	install()
	if err := svc.Send(context.Background(), mail.Message{To: []string{"a@example.org"}, Subject: "hello", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if got := r.lastHello(); got != "startup.example.org" {
		t.Fatalf("hello = %q", got)
	}
}
