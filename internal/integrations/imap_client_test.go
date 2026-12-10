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

func TestIMAPCheck(t *testing.T) {
	certServer := httptest.NewTLSServer(nil)
	cert := certServer.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	certServer.Close()
	for _, tc := range []struct {
		name, failure string
		want          imapCheckResult
	}{
		{"success", "", imapCheckOK},
		{"credentials", "LOGIN", imapCheckCredentialsRefused},
		{"unavailable", "UNAVAILABLE", imapCheckUnreachable},
		{"folder", "EXAMINE", imapCheckFolderMissing},
		{"protocol", "BAD", imapCheckUnreachable},
		{"timeout", "STALL", imapCheckUnreachable},
		{"certificate", "CERT", imapCheckUnreachable},
		{"egress", "EGRESS", imapCheckEgressRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			commands := make(chan string, 10)
			done := make(chan struct{})
			stallEnded := make(chan error, 1)
			go func() {
				defer close(done)
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(time.Second))
				if tc.failure == "STALL" {
					_, err := io.Copy(io.Discard, conn)
					stallEnded <- err
					return
				}
				_, _ = fmt.Fprint(conn, "* OK ready\r\n")
				scanner := bufio.NewScanner(conn)
				for scanner.Scan() {
					line := scanner.Text()
					fields := strings.Fields(line)
					if len(fields) < 2 {
						return
					}
					command := strings.ToUpper(fields[1])
					commands <- command
					switch {
					case tc.failure == "BAD":
						_, _ = fmt.Fprintf(conn, "%s BAD failure\r\n", fields[0])
						return
					case tc.failure == "UNAVAILABLE" && command == "LOGIN":
						_, _ = fmt.Fprintf(conn, "%s NO [UNAVAILABLE] private text\r\n", fields[0])
						return
					case command == tc.failure && command == "LOGIN":
						_, _ = fmt.Fprintf(conn, "%s NO [AUTHENTICATIONFAILED] private text\r\n", fields[0])
						return
					case command == tc.failure && command == "EXAMINE":
						_, _ = fmt.Fprintf(conn, "%s NO [NONEXISTENT] private text\r\n", fields[0])
						return
					case command == "EXAMINE":
						_, _ = fmt.Fprintf(conn, "* 0 EXISTS\r\n%s OK [READ-ONLY] done\r\n", fields[0])
					case command == "LOGOUT":
						_, _ = fmt.Fprintf(conn, "* BYE done\r\n%s OK done\r\n", fields[0])
						return
					default:
						_, _ = fmt.Fprintf(conn, "%s OK done\r\n", fields[0])
					}
				}
			}()
			host, port, err := net.SplitHostPort(listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			policy := egress.MustParse("any")
			if tc.failure == "EGRESS" {
				policy = egress.MustParse("public")
			}
			client := imapCheckClient{dialer: egress.Dialer{Policy: policy}, roots: roots, timeout: 150 * time.Millisecond}
			if tc.failure == "CERT" {
				client.roots = x509.NewCertPool()
			}
			started := time.Now()
			got := client.check(context.Background(), host, port, "user", "secret", "INBOX")
			elapsed := time.Since(started)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			_ = listener.Close()
			<-done
			if tc.failure == "STALL" {
				if elapsed < client.timeout {
					t.Fatal("client returned before its configured timeout")
				}
				select {
				case err := <-stallEnded:
					var timeout net.Error
					if errors.As(err, &timeout) && timeout.Timeout() {
						t.Fatal("fixture reached its own deadline before the client closed the connection")
					}
				default:
					t.Fatal("client never connected to the stalling fixture")
				}
			}
			close(commands)
			var seen []string
			for command := range commands {
				if command != "CAPABILITY" {
					seen = append(seen, command)
				}
			}
			if tc.name == "success" && strings.Join(seen, ",") != "LOGIN,EXAMINE,LOGOUT" {
				t.Fatalf("commands: %v", seen)
			}
		})
	}
}

func TestIMAPPollLoginClassification(t *testing.T) {
	certServer := httptest.NewTLSServer(nil)
	cert := certServer.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	certServer.Close()
	for _, tc := range []struct {
		name, response string
		refused        bool
	}{
		{"credentials", "NO [AUTHENTICATIONFAILED]", true},
		{"plain no", "NO", true},
		{"unavailable", "NO [UNAVAILABLE]", false},
		{"bad", "BAD", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_, _ = fmt.Fprint(conn, "* OK ready\r\n")
				scanner := bufio.NewScanner(conn)
				for scanner.Scan() {
					fields := strings.Fields(scanner.Text())
					if len(fields) < 2 {
						return
					}
					if strings.EqualFold(fields[1], "LOGIN") {
						_, _ = fmt.Fprintf(conn, "%s %s private-provider-text\r\n", fields[0], tc.response)
						return
					}
					_, _ = fmt.Fprintf(conn, "%s OK done\r\n", fields[0])
				}
			}()
			host, port, err := net.SplitHostPort(listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			client := imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}, roots: roots, timeout: time.Second}
			_, err = client.openPoll(context.Background(), host, port, "private-user", "private-password", "INBOX")
			<-done
			if err == nil || errors.Is(err, errIMAPCredentialsRefused) != tc.refused {
				t.Fatalf("classification: %v", err)
			}
			for _, secret := range []string{"private-provider-text", "private-user", "private-password"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatal("sensitive text in error")
				}
			}
		})
	}
}
