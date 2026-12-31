package integrations

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/inbound"
)

var appendFolder = regexp.MustCompile(`^\S+ APPEND "([^"]*)"`)

type sentFake struct {
	roots                        *x509.CertPool
	host, port                   string
	mu                           sync.Mutex
	commands                     []string
	appended                     []string
	folder                       string
	failAppend                   bool
	listsSpecialUseOnRequestOnly bool
	capabilities                 string
	capabilitiesAfterLogin       string
	rejectsExtendedList          bool
	rejectsCapabilityAfterLogin  bool
	answersCapabilityInPairs     bool
	loginCapabilities            string
	dropsAtLogout                bool
}

func newSentFake(t *testing.T, listed string) *sentFake {
	t.Helper()
	certServer := httptest.NewTLSServer(nil)
	cert := certServer.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	certServer.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	f := &sentFake{roots: roots, host: host, port: port}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go f.serve(conn, listed)
		}
	}()
	return f
}

func (f *sentFake) serve(conn net.Conn, listed string) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(conn)
	_, _ = fmt.Fprint(conn, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
	loggedIn := false
	var held []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return
		}
		command := strings.ToUpper(fields[1])
		f.mu.Lock()
		f.commands = append(f.commands, command)
		f.mu.Unlock()
		switch command {
		case "CAPABILITY":
			if loggedIn && f.rejectsCapabilityAfterLogin {
				_, _ = fmt.Fprintf(conn, "%s BAD CAPABILITY is not allowed now\r\n", fields[0])
				continue
			}
			capabilities := f.capabilities
			if loggedIn && f.capabilitiesAfterLogin != "" {
				capabilities = f.capabilitiesAfterLogin
			}
			if loggedIn && f.answersCapabilityInPairs {
				held = append(held, fields[0])
				if len(held) < 2 {
					continue
				}
				for range held {
					_, _ = fmt.Fprintf(conn, "* CAPABILITY IMAP4rev1 %s\r\n", capabilities)
				}
				for _, tag := range held {
					_, _ = fmt.Fprintf(conn, "%s OK done\r\n", tag)
				}
				held = nil
				continue
			}
			_, _ = fmt.Fprintf(conn, "* CAPABILITY IMAP4rev1 %s\r\n%s OK done\r\n", capabilities, fields[0])
		case "LOGIN":
			loggedIn = true
			if f.loginCapabilities != "" {
				_, _ = fmt.Fprintf(conn, "%s OK [CAPABILITY %s] done\r\n", fields[0], f.loginCapabilities)
				continue
			}
			_, _ = fmt.Fprintf(conn, "%s OK done\r\n", fields[0])
		case "LIST":
			if f.rejectsExtendedList && strings.Contains(strings.ToUpper(line), "RETURN") {
				_, _ = fmt.Fprintf(conn, "%s BAD extended LIST is not understood\r\n", fields[0])
				continue
			}
			shown := listed
			if f.listsSpecialUseOnRequestOnly && !strings.Contains(strings.ToUpper(line), "SPECIAL-USE") {
				shown = strings.ReplaceAll(listed, "\\Sent ", "")
			}
			_, _ = fmt.Fprintf(conn, "* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n%s%s OK done\r\n", shown, fields[0])
		case "APPEND":
			open, close := strings.LastIndex(line, "{"), strings.LastIndex(line, "}")
			size, _ := strconv.Atoi(strings.TrimSuffix(line[open+1:close], "+"))
			if f.failAppend {
				_, _ = fmt.Fprintf(conn, "%s NO [OVERQUOTA] private text\r\n", fields[0])
				return
			}
			_, _ = fmt.Fprint(conn, "+ go ahead\r\n")
			body := make([]byte, size)
			if _, err := io.ReadFull(r, body); err != nil {
				return
			}
			_, _ = r.ReadString('\n')
			f.mu.Lock()
			f.folder = appendFolder.FindStringSubmatch(line)[1]
			f.appended = append(f.appended, string(body))
			f.mu.Unlock()
			_, _ = fmt.Fprintf(conn, "%s OK [APPENDUID 1 1] done\r\n", fields[0])
		case "LOGOUT":
			if f.dropsAtLogout {
				return
			}
			_, _ = fmt.Fprintf(conn, "* BYE done\r\n%s OK done\r\n", fields[0])
			return
		default:
			_, _ = fmt.Fprintf(conn, "%s OK done\r\n", fields[0])
		}
	}
}

func (f *sentFake) wire(m *smtpBox) {
	client := &imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}, roots: f.roots, timeout: 2 * time.Second}
	m.e.svc.appendSent = func(ctx context.Context, _, _, user, pass string, data []byte) error {
		return client.appendSent(ctx, f.host, f.port, user, pass, data)
	}
}

func TestASentReplyIsCopiedToTheMailboxsSentFolder(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	imap := newSentFake(t, "* LIST (\\Sent \\HasNoChildren) \"/\" \"Sent Items\"\r\n")
	imap.wire(m)
	if _, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Order 42")); err != nil {
		t.Fatal(err)
	}
	sent := m.smtp.Messages()
	if len(sent) != 1 || len(imap.appended) != 1 || imap.folder != "Sent Items" {
		t.Fatalf("smtp %d, appended %d into %q", len(sent), len(imap.appended), imap.folder)
	}
	if imap.appended[0] != sent[0].Data {
		t.Errorf("the Sent copy differs from what was mailed:\n%s\n---\n%s", imap.appended[0], sent[0].Data)
	}
}

func TestAServerThatHangsUpAtSignOutChangesNoOutcome(t *testing.T) {
	f := newSentFake(t, "* LIST (\\Sent \\HasNoChildren) \"/\" \"Sent\"\r\n")
	f.dropsAtLogout = true
	client := &imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}, roots: f.roots, timeout: 2 * time.Second}
	if got := client.check(t.Context(), f.host, f.port, "user@example.com", "password", "INBOX"); got != imapCheckOK {
		t.Errorf("the check of a mailbox that opened = %q", got)
	}
	if err := client.appendSent(t.Context(), f.host, f.port, "user@example.com", "password", []byte("Subject: Hi\r\n\r\nHello\r\n")); err != nil {
		t.Errorf("a copy the server took = %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.appended) != 1 {
		t.Errorf("appended %d", len(f.appended))
	}
}

func TestAReplyIsStillSentWhenTheSentCopyCannotBeMade(t *testing.T) {
	for name, setup := range map[string]func(*sentFake) *sentFake{
		"there is no Sent folder": func(*sentFake) *sentFake { return nil },
		"the append is refused": func(f *sentFake) *sentFake {
			f.failAppend = true
			return f
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newSMTPBox(t, true, "127.0.0.1")
			listed := "* LIST (\\Sent \\HasNoChildren) \"/\" \"Sent\"\r\n"
			if name == "there is no Sent folder" {
				listed = ""
			}
			imap := newSentFake(t, listed)
			setup(imap)
			imap.wire(m)
			sent, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
			if err != nil || sent.ProviderID == "" || len(m.smtp.Messages()) != 1 {
				t.Fatalf("send: %+v %v (delivered %d)", sent, err, len(m.smtp.Messages()))
			}
			if len(imap.appended) != 0 {
				t.Fatalf("appended %d", len(imap.appended))
			}
			if strings.Contains(m.e.logs.String(), "private text") || strings.Contains(m.e.logs.String(), "ana@customer.example") {
				t.Fatal("the log carries server text or the recipient")
			}
		})
	}
}

func TestAReplyIsStillSentWhenTheMailboxCannotBeReachedForTheCopy(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	m.e.svc.appendSent = func(context.Context, string, string, string, string, []byte) error { return io.ErrUnexpectedEOF }
	if _, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi")); err != nil || len(m.smtp.Messages()) != 1 {
		t.Fatalf("send: %v (delivered %d)", err, len(m.smtp.Messages()))
	}
}

func TestNothingIsCopiedToSentWhenTheReplyWasNotSent(t *testing.T) {
	for name, setup := range map[string]func(*smtpBox){
		"the recipient is refused":        func(m *smtpBox) { m.smtp.RejectRcpt = "550 5.1.1 no such user" },
		"the outcome is unknown":          func(m *smtpBox) { m.smtp.DropAfterData = true },
		"the sign-in is refused":          func(m *smtpBox) { m.smtp.Pass = "changed" },
		"the message is for someone else": func(m *smtpBox) {},
	} {
		t.Run(name, func(t *testing.T) {
			m := newSMTPBox(t, true, "127.0.0.1")
			calls := 0
			m.e.svc.appendSent = func(context.Context, string, string, string, string, []byte) error { calls++; return nil }
			setup(m)
			req := m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi")
			if name == "the message is for someone else" {
				req.To = "other@elsewhere.example"
			}
			if _, err := m.send(req); err == nil || calls != 0 {
				t.Fatalf("err %v, copies %d", err, calls)
			}
		})
	}
}

func TestTheSentCopyIsBounded(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	called := false
	m.e.svc.appendSent = func(context.Context, string, string, string, string, []byte) error { called = true; return nil }
	m.e.svc.copyToSent(context.Background(), Credentials{}, make([]byte, maxSentCopyBytes+1))
	m.e.svc.copyToSent(context.Background(), Credentials{}, nil)
	if called {
		t.Fatal("an empty or oversized message was copied")
	}
	m.e.svc.copyToSent(context.Background(), Credentials{}, []byte("x"))
	if !called {
		t.Fatal("a normal message wasn't copied")
	}
}

func TestASentReplyIsCopiedWhenTheServerListsSpecialUseOnlyOnRequest(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	imap := newSentFake(t, "* LIST (\\Sent \\HasNoChildren) \"/\" \"Sent Items\"\r\n")
	imap.listsSpecialUseOnRequestOnly = true
	imap.capabilities = "SPECIAL-USE"
	imap.wire(m)
	if _, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Order 42")); err != nil {
		t.Fatal(err)
	}
	if len(imap.appended) != 1 || imap.folder != "Sent Items" {
		t.Fatalf("appended %d into %q", len(imap.appended), imap.folder)
	}
}

func TestTheSentCopyNeverWaitsPastHalfOfTheTimeTheCallerHasLeft(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	var copyDeadline time.Time
	m.e.svc.appendSent = func(ctx context.Context, _, _, _, _ string, _ []byte) error {
		copyDeadline, _ = ctx.Deadline()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	callerDeadline, _ := ctx.Deadline()
	req := m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi")
	if _, err := m.e.svc.SendMessage(ctx, req); err != nil {
		t.Fatal(err)
	}
	if copyDeadline.IsZero() || copyDeadline.After(callerDeadline.Add(-3*time.Second)) {
		t.Fatalf("the copy may run until %v, the caller's deadline is %v", copyDeadline, callerDeadline)
	}
}

func TestASentReplyIsCopiedWhenTheServerMarksSentInOrdinaryListAndRefusesTheExtendedOne(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	imap := newSentFake(t, "* LIST (\\Sent \\HasNoChildren) \"/\" \"Sent Items\"\r\n")
	imap.rejectsExtendedList = true
	imap.wire(m)
	if _, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Order 42")); err != nil {
		t.Fatal(err)
	}
	if len(imap.appended) != 1 || imap.folder != "Sent Items" {
		t.Fatalf("appended %d into %q", len(imap.appended), imap.folder)
	}
}

func TestASentReplyIsCopiedWhenTheServerRefusesTheCapabilityCommandAfterLogin(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	imap := newSentFake(t, "* LIST (\\Sent \\HasNoChildren) \"/\" \"Sent Items\"\r\n")
	imap.rejectsCapabilityAfterLogin = true
	imap.listsSpecialUseOnRequestOnly = true
	imap.loginCapabilities = "IMAP4rev1 SPECIAL-USE"
	imap.wire(m)
	if _, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Order 42")); err != nil {
		t.Fatal(err)
	}
	imap.mu.Lock()
	defer imap.mu.Unlock()
	if len(imap.appended) != 1 || imap.folder != "Sent Items" {
		t.Fatalf("appended %d into %q after the server refused CAPABILITY", len(imap.appended), imap.folder)
	}
}

func TestASentReplyIsCopiedWhenBothCapabilityAnswersArriveBeforeEitherCommandEnds(t *testing.T) {
	imap := newSentFake(t, "* LIST (\\Sent \\HasNoChildren) \"/\" \"Sent Items\"\r\n")
	imap.listsSpecialUseOnRequestOnly = true
	imap.capabilitiesAfterLogin = "SPECIAL-USE"
	imap.answersCapabilityInPairs = true
	client := &imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}, roots: imap.roots, timeout: 2 * time.Second}
	const attempts = 20
	for range attempts {
		if err := client.appendSent(context.Background(), imap.host, imap.port, smtpTestLogin, smtpTestPassword, []byte("Subject: x\r\n\r\nbody\r\n")); err != nil {
			t.Fatal(err)
		}
	}
	imap.mu.Lock()
	defer imap.mu.Unlock()
	if len(imap.appended) != attempts {
		t.Fatalf("the Sent copy was made %d times out of %d when both CAPABILITY answers arrive together", len(imap.appended), attempts)
	}
}

func TestASentReplyIsCopiedWhenTheSignInAnswerCarriesTheCapabilitiesFromBeforeSignIn(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	imap := newSentFake(t, "* LIST (\\Sent \\HasNoChildren) \"/\" \"Sent Items\"\r\n")
	imap.listsSpecialUseOnRequestOnly = true
	imap.loginCapabilities = "IMAP4rev1"
	imap.capabilitiesAfterLogin = "SPECIAL-USE"
	imap.wire(m)
	if _, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Order 42")); err != nil {
		t.Fatal(err)
	}
	imap.mu.Lock()
	defer imap.mu.Unlock()
	if len(imap.appended) != 1 || imap.folder != "Sent Items" {
		t.Fatalf("appended %d into %q when the sign-in answer carries the old capabilities", len(imap.appended), imap.folder)
	}
}

func TestASentReplyIsCopiedWhenTheServerAnnouncesSpecialUseOnlyAfterLogin(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 4 {
		previous := runtime.GOMAXPROCS(4)
		t.Cleanup(func() { runtime.GOMAXPROCS(previous) })
	}
	const workers, perWorker = 8, 600
	imap := newSentFake(t, "* LIST (\\Sent \\HasNoChildren) \"/\" \"Sent Items\"\r\n")
	imap.listsSpecialUseOnRequestOnly = true
	imap.capabilitiesAfterLogin = "SPECIAL-USE"
	client := &imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}, roots: imap.roots, timeout: 2 * time.Second}
	var group sync.WaitGroup
	failures := make(chan error, workers*perWorker)
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for range perWorker {
				if err := client.appendSent(context.Background(), imap.host, imap.port, smtpTestLogin, smtpTestPassword, []byte("Subject: x\r\n\r\nbody\r\n")); err != nil {
					failures <- err
				}
			}
		}()
	}
	group.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	imap.mu.Lock()
	defer imap.mu.Unlock()
	if len(imap.appended) != workers*perWorker {
		t.Fatalf("the Sent copy was made %d times out of %d when the server announces SPECIAL-USE only after login", len(imap.appended), workers*perWorker)
	}
}
