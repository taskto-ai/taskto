package integrations

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
)

type imapCheckResult string

const (
	imapCheckOK                 imapCheckResult = "ok"
	imapCheckUnreachable        imapCheckResult = "integration_unreachable"
	imapCheckEgressRefused      imapCheckResult = imapCheckResult(apierr.CodeEgressRefused)
	imapCheckCredentialsRefused imapCheckResult = "integration_credentials_refused"
	imapCheckFolderMissing      imapCheckResult = "integration_folder_missing"
	imapCheckTimeout                            = 20 * time.Second
)

type imapCheckClient struct {
	dialer  egress.Dialer
	roots   *x509.CertPool
	timeout time.Duration
}

func (c *imapCheckClient) check(ctx context.Context, host, port, username, password, folder string) imapCheckResult {
	conn, cleanup, err := c.connect(ctx, host, port)
	if err != nil {
		if errors.Is(err, egress.ErrRefused) {
			return imapCheckEgressRefused
		}
		return imapCheckUnreachable
	}
	defer cleanup()
	client := imapclient.New(conn, nil)
	defer client.Close()
	if err := client.Login(username, password).Wait(); err != nil {
		if imapCredentialsRefused(err) {
			return imapCheckCredentialsRefused
		}
		return imapCheckUnreachable
	}
	if _, err := client.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		var response *imap.Error
		if errors.As(err, &response) && response.Type == imap.StatusResponseTypeNo && response.Code == imap.ResponseCodeNonExistent {
			return imapCheckFolderMissing
		}
		return imapCheckUnreachable
	}
	if err := client.Logout().Wait(); err != nil {
		return imapCheckUnreachable
	}
	return imapCheckOK
}

func imapCredentialsRefused(err error) bool {
	var response *imap.Error
	return errors.As(err, &response) && response.Type == imap.StatusResponseTypeNo && response.Code != imap.ResponseCodeUnavailable
}

func (c *imapCheckClient) connect(ctx context.Context, host, port string) (net.Conn, func(), error) {
	timeout := c.timeout
	if timeout <= 0 {
		timeout = imapCheckTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	conn, err := c.dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		cancel()
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	cleanup := func() {
		stop()
		_ = conn.Close()
		cancel()
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			cleanup()
			return nil, nil, err
		}
	}
	secure := tls.Client(conn, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, RootCAs: c.roots})
	if err := secure.HandshakeContext(ctx); err != nil {
		cleanup()
		return nil, nil, err
	}
	return secure, cleanup, nil
}
