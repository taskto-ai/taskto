package integrations

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"taskto.ai/taskto/internal/egress"
)

const maxSentCopyBytes = 1 << 20

func (s *Service) copyToSent(ctx context.Context, creds Credentials, data []byte) {
	if len(data) == 0 || len(data) > maxSentCopyBytes {
		return
	}
	budget := imapCheckTimeout
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/2)
	}
	if budget <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	appendSent := s.appendSent
	if appendSent == nil {
		appendSent = (&imapCheckClient{dialer: egress.Dialer{Policy: s.egress}}).appendSent
	}
	err := appendSent(ctx, creds.Settings["host"], creds.Settings["port"], creds.Settings["username"], creds.Extra["password"].Reveal(), data)
	if err != nil {
		slog.WarnContext(ctx, "integrations: a sent reply was not copied to the mailbox's Sent folder")
	}
}

func (c *imapCheckClient) appendSent(ctx context.Context, host, port, username, password string, data []byte) error {
	conn, cleanup, err := c.connect(ctx, host, port)
	if err != nil {
		return err
	}
	defer cleanup()
	client := imapclient.New(&imapReadBound{Conn: conn, left: maxSentCopyBytes}, nil)
	defer client.Close()
	if err := client.Login(username, password).Wait(); err != nil {
		return err
	}
	caps, err := client.Capability().Wait()
	if err != nil || caps == nil {
		caps = client.Caps()
	}
	var listOptions *imap.ListOptions
	if caps.Has(imap.CapSpecialUse) {
		listOptions = &imap.ListOptions{ReturnSpecialUse: true}
	}
	boxes, err := client.List("", "*", listOptions).Collect()
	if err != nil {
		return err
	}
	folder := ""
	for _, box := range boxes {
		if slices.Contains(box.Attrs, imap.MailboxAttrSent) {
			folder = box.Mailbox
			break
		}
	}
	if folder == "" {
		return nil
	}
	command := client.Append(folder, int64(len(data)), &imap.AppendOptions{Flags: []imap.Flag{imap.FlagSeen}})
	if _, err := command.Write(data); err != nil {
		return err
	}
	if err := command.Close(); err != nil {
		return err
	}
	if _, err := command.Wait(); err != nil {
		return err
	}
	_ = client.Logout().Wait()
	return nil
}
