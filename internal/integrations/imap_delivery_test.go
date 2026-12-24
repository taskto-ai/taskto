package integrations

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/egress"
)

func TestIMAPDeliveryToApprovedApp(t *testing.T) {
	e := newEnv(t, "")
	accounts := auth.New(e.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken})
	spaces := access.New(e.db, accounts)
	appSvc := apps.New(e.db, spaces).WithPlatform(apps.Platform{ProviderKinds: func(p string) []string {
		if p == "email_imap" {
			return []string{"messages"}
		}
		return nil
	}})
	mux := http.NewServeMux()
	accounts.Routes(mux)
	spaces.Routes(mux)
	e.svc.Routes(mux, accounts, spaces)
	appSvc.Routes(mux)
	appSvc.ApprovalRoutes(mux, accounts)
	e.h = accounts.ClientAddr(auth.CSRF(mux))
	owner, ws := e.setup()
	space := e.privateSpace(owner, ws)
	in := e.create(owner, ws, map[string]any{"provider": "email_imap", "name": "mail", "settings": map[string]string{"host": "mail.example.com", "port": "993", "username": "user@example.com"}, "secrets": map[string]string{"password": "password"}})
	if _, err := e.db.Exec(`INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`, in.ID, space); err != nil {
		t.Fatal(err)
	}
	var def any
	if err := json.Unmarshal([]byte(`{"components":[{"id":"root","component":"Text","text":"Inbox"}],"collection":{"fields":[{"name":"sender","type":"string"},{"name":"subject","type":"string"},{"name":"body","type":"string"}]},"actions":{"add":{"kind":"insert"}},"integrations":{"inbox":{"kind":"messages","on":{"message.received":{"set":{"sender":{"from":"from_address"},"subject":{"from":"subject"},"body":{"from":"body"}}}}}}}`), &def); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d/apps", ws, space)
	rec := owner.do(http.MethodPost, base, map[string]any{"name": "Inbox", "definition": def})
	expect(t, rec, http.StatusCreated)
	app := decode[apps.App](t, rec)
	path := fmt.Sprintf("%s/%d", base, app.ID)
	rec = owner.do(http.MethodGet, path+"/integrations", nil)
	expect(t, rec, http.StatusOK)
	status := decode[apps.IntegrationStatus](t, rec)
	if len(status.Slots) != 1 {
		t.Fatalf("slots: %+v", status.Slots)
	}
	rec = owner.do(http.MethodPost, path+"/integrations/inbox/request", map[string]any{"contract_hash": status.Slots[0].ContractHash})
	expect(t, rec, http.StatusOK)
	approval := decode[apps.IntegrationApproval](t, rec)
	rec = owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/integration-approvals/%d/approve", ws, approval.ID), map[string]any{"integration_id": in.ID})
	expect(t, rec, http.StatusOK)
	rec = owner.do(http.MethodPost, path+"/publish", map[string]any{"version": app.Version, "acknowledge": []any{}})
	expect(t, rec, http.StatusOK)
	e.svc.UseMessages(appSvc, appSvc)

	certServer := httptest.NewTLSServer(nil)
	cert := certServer.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	certServer.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var next atomic.Uint32
	next.Store(2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				_, _ = fmt.Fprint(conn, "* OK ready\r\n")
				scanner := bufio.NewScanner(conn)
				for scanner.Scan() {
					fields := strings.Fields(scanner.Text())
					if len(fields) < 2 {
						return
					}
					tag := fields[0]
					switch strings.ToUpper(fields[1]) {
					case "CAPABILITY":
						_, _ = fmt.Fprintf(conn, "* CAPABILITY IMAP4rev1\r\n%s OK done\r\n", tag)
					case "LOGIN":
						_, _ = fmt.Fprintf(conn, "%s OK done\r\n", tag)
					case "EXAMINE":
						_, _ = fmt.Fprintf(conn, "* %d EXISTS\r\n* OK [UIDVALIDITY 42] valid\r\n* OK [UIDNEXT %d] next\r\n%s OK [READ-ONLY] done\r\n", next.Load()-1, next.Load(), tag)
					case "UID":
						switch strings.ToUpper(fields[2]) {
						case "SEARCH":
							uid := "2"
							if next.Load() == 2 {
								uid = "1"
							}
							_, _ = fmt.Fprintf(conn, "* SEARCH %s\r\n%s OK done\r\n", uid, tag)
						case "FETCH":
							raw := "From: Ada <ada@example.test>\r\nSubject: New message\r\nMessage-ID: <new@example.test>\r\n\r\nHello"
							uid := fields[3]
							if uid == "1" {
								raw = "From: old@example.test\r\nSubject: Old\r\nMessage-ID: <old@example.test>\r\n\r\nOld mail"
							}
							if strings.Contains(scanner.Text(), "INTERNALDATE") {
								_, _ = fmt.Fprintf(conn, "* %s FETCH (UID %s INTERNALDATE \"01-Jan-2026 00:00:00 +0000\")\r\n%s OK done\r\n", uid, uid, tag)
							} else if strings.Contains(scanner.Text(), "RFC822.SIZE") {
								_, _ = fmt.Fprintf(conn, "* %s FETCH (UID %s RFC822.SIZE %d)\r\n%s OK done\r\n", uid, uid, len(raw), tag)
							} else {
								_, _ = fmt.Fprintf(conn, "* %s FETCH (UID %s BODY[]<0> {%d}\r\n%s)\r\n%s OK done\r\n", uid, uid, len(raw), raw, tag)
							}
						default:
							return
						}
					case "LOGOUT":
						_, _ = fmt.Fprintf(conn, "* BYE done\r\n%s OK done\r\n", tag)
						return
					default:
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); <-done })
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	client := imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}, roots: roots}
	poll := func() {
		t.Helper()
		err := e.svc.pollMailboxWith(context.Background(), ws, in.ID, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
			return client.openPoll(ctx, host, port, c.Settings["username"], c.Extra["password"].Reveal(), c.Settings["folder"])
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	count := func(table string) int {
		t.Helper()
		var n int
		if err := e.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	poll()
	if count("integration_messages") != 0 || count("records") != 0 {
		t.Fatal("old mail imported")
	}
	snap, err := e.store.imapSnapshot(context.Background(), ws, in.ID)
	if err != nil || snap.Cursor == nil || snap.Cursor.NextUID != 2 {
		t.Fatalf("cursor: %+v %v", snap.Cursor, err)
	}
	next.Store(3)
	poll()
	e.svc.drainMessages(context.Background())
	if _, err := e.db.Exec(`UPDATE integration_cursors SET next_uid = 2 WHERE integration_id = ?`, in.ID); err != nil {
		t.Fatal(err)
	}
	poll()
	e.svc.drainMessages(context.Background())
	if count("integration_messages") != 1 || count("records") != 1 {
		t.Fatal("new message was not delivered exactly once")
	}
	var data string
	if err := e.db.QueryRow(`SELECT data FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.ID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(data), &fields); err != nil {
		t.Fatal(err)
	}
	if fields["sender"] != "ada@example.test" || fields["subject"] != "New message" || fields["body"] != "Hello" {
		t.Fatalf("record: %v", fields)
	}
}
