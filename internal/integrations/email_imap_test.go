package integrations

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/egress"
)

func TestEmailIMAPSettings(t *testing.T) {
	p := emailIMAP{}
	base := map[string]string{"host": "mail.example.com", "port": "993", "username": "user@example.com", "folder": "INBOX"}
	for _, host := range []string{"http://x", "1.2.3.4", "a..b", "é.example", "localhost"} {
		v := map[string]string{}
		for k, x := range base {
			v[k] = x
		}
		v["host"] = host
		if checkSettings(p, v) == nil {
			t.Errorf("accepted host %q", host)
		}
	}
	base["folder"] = "[Gmail]/All Mail"
	if checkSettings(p, base) != nil {
		t.Fatal("valid settings rejected")
	}
	for _, v := range []string{"", "bad\nvalue", strings.Repeat("x", 513)} {
		if p.CheckSecret("password", v) == nil {
			t.Fatal("invalid password accepted")
		}
	}
}

func TestEmailIMAPAccountChangeRequiresPassword(t *testing.T) {
	e := newEnv(t, "")
	owner, ws := e.setup()
	settings := map[string]string{"host": "mail.example.com", "port": "993", "username": "first@example.com"}
	in := e.create(owner, ws, map[string]any{
		"provider": "email_imap", "name": "mail", "settings": settings,
		"secrets": map[string]string{"password": "app-password"},
	})
	path := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
	settings["host"] = "MAIL.EXAMPLE.COM"
	settings["folder"] = "Support"
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings}), http.StatusOK)
	settings["host"] = "other.example.com"
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings}), http.StatusBadRequest)
	settings["host"] = "mail.example.com"
	settings["username"] = "other@example.com"
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings}), http.StatusBadRequest)
	settings["host"] = "other.example.com"
	expect(t, owner.do(http.MethodPatch, path, map[string]any{
		"settings": settings, "secrets": map[string]string{"password": "new-app-password"},
	}), http.StatusOK)
}

func TestEmailIMAPAdminCheck(t *testing.T) {
	for _, tc := range []struct {
		failure string
		code    imapCheckResult
	}{{"", imapCheckOK}, {"LOGIN", imapCheckCredentialsRefused}, {"EXAMINE", imapCheckFolderMissing}} {
		t.Run(string(tc.code), func(t *testing.T) {
			certServer := httptest.NewTLSServer(nil)
			cert := certServer.TLS.Certificates[0]
			roots := x509.NewCertPool()
			roots.AddCert(certServer.Certificate())
			certServer.Close()
			l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := l.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_, _ = fmt.Fprint(conn, "* OK ready\r\n")
				sc := bufio.NewScanner(conn)
				for sc.Scan() {
					f := strings.Fields(sc.Text())
					if len(f) < 2 {
						return
					}
					cmd := strings.ToUpper(f[1])
					if cmd == "LOGIN" && (len(f) != 4 || strings.Trim(f[2], `"`) != "user@example.com" || strings.Trim(f[3], `"`) != "new-app-password") {
						t.Error("LOGIN did not use the updated credentials")
						return
					}
					if cmd == tc.failure {
						code := "AUTHENTICATIONFAILED"
						if cmd == "EXAMINE" {
							code = "NONEXISTENT"
						}
						_, _ = fmt.Fprintf(conn, "%s NO [%s] private text\r\n", f[0], code)
						return
					}
					switch cmd {
					case "EXAMINE":
						_, _ = fmt.Fprintf(conn, "* 0 EXISTS\r\n%s OK [READ-ONLY] done\r\n", f[0])
					case "LOGOUT":
						_, _ = fmt.Fprintf(conn, "* BYE done\r\n%s OK done\r\n", f[0])
						return
					default:
						_, _ = fmt.Fprintf(conn, "%s OK done\r\n", f[0])
					}
				}
			}()
			host, port, err := net.SplitHostPort(l.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			e := newEnv(t, "")
			owner, ws := e.setup()
			member := e.invite(owner, ws, "member@example.com", "member")
			in := e.create(owner, ws, map[string]any{"provider": "email_imap", "name": "mail", "settings": map[string]string{"host": "MAIL.EXAMPLE.COM", "port": "993", "username": "user@example.com"}, "secrets": map[string]string{"password": "app-password"}})
			if in.Settings["host"] != "mail.example.com" || in.Settings["folder"] != "INBOX" || in.Secrets["password"] != "set" {
				t.Fatalf("integration = %+v", in)
			}
			one := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
			updated := owner.do(http.MethodPatch, one, map[string]any{"secrets": map[string]string{"password": "new-app-password"}})
			expect(t, updated, http.StatusOK)
			events := e.events(ws, "integration_updated")
			if len(events) != 1 || !strings.Contains(fmt.Sprint(events[0].Details["fields"]), "password") {
				t.Fatalf("update audit = %+v", events)
			}
			path := one + "/check"
			expect(t, member.do(http.MethodPost, path, nil), http.StatusForbidden)
			c := &imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}, roots: roots}
			e.svc.imapCheck = func(ctx context.Context, _, _, user, pass, folder string) imapCheckResult {
				if e.db.Stats().InUse != 0 {
					t.Error("remote check held a database connection")
				}
				return c.check(ctx, host, port, user, pass, folder)
			}
			rec := owner.do(http.MethodPost, path, nil)
			expect(t, rec, http.StatusOK)
			got := decode[CheckResult](t, rec)
			if !got.Remote || got.OK != (tc.code == imapCheckOK) || (tc.code != imapCheckOK && string(got.Code) != string(tc.code)) {
				t.Fatalf("result = %+v", got)
			}
			<-done
			if strings.Contains(e.bodies.String(), "app-password") || strings.Contains(e.logs.String(), "app-password") || strings.Contains(rec.Body.String(), "private text") {
				t.Fatal("secret or server text exposed")
			}
		})
	}
}

func TestEmailIMAPCheckReportsAnEgressRefusalApartFromUnreachable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	host, port, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	refused := &imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("public")}}
	if got := refused.check(context.Background(), host, port, "user@example.com", "password", "INBOX"); got != imapCheckEgressRefused {
		t.Fatalf("a refused address gave %q", got)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	allowed := &imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}}
	if got := allowed.check(context.Background(), host, port, "user@example.com", "password", "INBOX"); got != imapCheckUnreachable {
		t.Fatalf("an allowed address nobody answers gave %q", got)
	}
}
