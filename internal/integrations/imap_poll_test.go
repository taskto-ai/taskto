package integrations

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
)

func TestIMAPPollReadOnly(t *testing.T) {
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
	commands := make(chan string, 20)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = fmt.Fprint(conn, "* OK ready\r\n")
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			line := scanner.Text()
			commands <- line
			fields := strings.Fields(line)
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
				_, _ = fmt.Fprintf(conn, "* 2 EXISTS\r\n* OK [UIDVALIDITY 42] valid\r\n* OK [UIDNEXT 100001] next\r\n%s OK [READ-ONLY] done\r\n", tag)
			case "UID":
				switch strings.ToUpper(fields[2]) {
				case "SEARCH":
					if strings.Contains(line, "1:1024") {
						_, _ = fmt.Fprintf(conn, "* SEARCH 3 1000\r\n%s OK done\r\n", tag)
					} else if strings.Contains(line, "65537:100000") && strings.Contains(line, "SINCE") {
						_, _ = fmt.Fprintf(conn, "* SEARCH 80000\r\n%s OK done\r\n", tag)
					} else if strings.Contains(line, "2049:3072") {
						_, _ = fmt.Fprintf(conn, "* SEARCH 5000\r\n%s OK done\r\n", tag)
					} else {
						_, _ = fmt.Fprintf(conn, "* SEARCH\r\n%s OK done\r\n", tag)
					}
				case "FETCH":
					uid := fields[3]
					raw := "From: Bo <bo@example.test>\r\nSubject: hello\r\n\r\nbody"
					switch {
					case strings.Contains(line, "RFC822.SIZE"):
						size := len(raw)
						if uid != "3" {
							size = maxEmailBytes + 1
						}
						_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID %s RFC822.SIZE %d)\r\n%s OK done\r\n", uid, size, tag)
					case strings.Contains(line, "BODYSTRUCTURE"):
						headers := "From: Bo <bo@example.test>\r\nSubject: Oversized\r\nMessage-ID: <large@example.test>\r\n\r\n"
						if uid == "1001" {
							headers = strings.Repeat("a", maxIMAPHeaders+1)
						}
						structure := `(("TEXT" "PLAIN" NIL NIL NIL "7BIT" 10 1 NIL NIL NIL NIL)("APPLICATION" "OCTET-STREAM" ("NAME" "fixture.bin") NIL NIL "BASE64" 2000000 NIL ("ATTACHMENT" ("FILENAME" "fixture.bin")) NIL NIL) "MIXED" NIL NIL NIL NIL)`
						_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID %s BODYSTRUCTURE %s BODY[HEADER]<0> {%d}\r\n%s)\r\n%s OK done\r\n", uid, structure, len(headers), headers, tag)
					default:
						_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID %s BODY[]<0> {%d}\r\n%s)\r\n%s OK done\r\n", uid, len(raw), raw, tag)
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
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	client := imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}, roots: roots}
	session, err := client.openPoll(context.Background(), host, port, "user", "password", "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	defer session.cleanup()
	if session.mailbox != (imapMailbox{UIDValidity: 42, UIDNext: 100001}) {
		t.Fatal(session.mailbox)
	}
	found, err := session.discover(1, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(found.UIDs) != "[3 1000]" || found.Next != 1025 {
		t.Fatal(found)
	}
	empty, err := session.discover(found.Next, time.Time{})
	if err != nil || len(empty.UIDs) != 0 || empty.Next != 2049 {
		t.Fatalf("%+v %v", empty, err)
	}
	if _, err := session.discover(empty.Next, time.Time{}); err == nil {
		t.Fatal("accepted a UID outside the requested window")
	}
	since := time.Now().AddDate(0, 0, -5)
	window, err := session.discover(1, since)
	if err != nil || len(window.UIDs) != 0 || window.Next != 65537 {
		t.Fatalf("empty date search window: %+v %v", window, err)
	}
	window, err = session.discover(window.Next, since)
	if err != nil || fmt.Sprint(window.UIDs) != "[80000]" || window.Next != session.mailbox.UIDNext {
		t.Fatalf("next date search window: %+v %v", window, err)
	}
	message, err := session.fetch(3, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if message.Subject != "hello" || message.Body != "body" || message.FromAddress != "bo@example.test" {
		t.Fatalf("message: %+v", message)
	}
	large, err := session.fetch(1000, time.Now())
	if err != nil || large.ProviderID != "<large@example.test>" || large.Subject != "Oversized" || large.Body != "(message too large)" || large.Attachments != 1 {
		t.Fatalf("oversized message: %+v, %v", large, err)
	}
	if _, err := session.fetch(1001, time.Now()); !errors.Is(err, errIMAPMessageRejected) {
		t.Fatalf("overlong headers: %v", err)
	}
	session.close()
	<-done
	close(commands)
	for line := range commands {
		fields := strings.Fields(line)
		command := strings.ToUpper(fields[1])
		if command == "UID" {
			command += " " + strings.ToUpper(fields[2])
			if command == "UID FETCH" {
				command := strings.ToUpper(line)
				switch {
				case strings.Contains(command, "RFC822.SIZE") && !strings.Contains(command, "BODY"):
				case fields[3] == "3" && strings.Contains(command, "BODY.PEEK[]<0.1048577>"):
				case fields[3] != "3" && strings.Contains(command, "BODY.PEEK[HEADER]<0.65537>") && strings.Contains(command, "BODYSTRUCTURE"):
				default:
					t.Fatalf("unexpected fetch: %s", line)
				}
			}
		}
		switch command {
		case "CAPABILITY", "LOGIN", "EXAMINE", "UID SEARCH", "UID FETCH", "LOGOUT":
		default:
			t.Fatalf("unexpected command: %s", line)
		}
	}
}

func TestIMAPPollReadLimit(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() {
		_, _ = io.WriteString(server, "fixture")
	}()
	bounded := &imapReadBound{Conn: client, left: 4}
	got, err := io.ReadAll(bounded)
	if string(got) != "fixt" || !errors.Is(err, errIMAPReadLimit) {
		t.Fatalf("read = %q, error = %v", got, err)
	}
}
