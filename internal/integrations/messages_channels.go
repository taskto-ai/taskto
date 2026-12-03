package integrations

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/inbound"
)

func (s *Service) ReplyChannels(ctx context.Context, workspaceID, integrationID, spaceID int64) ([]string, error) {
	var creds Credentials
	usable := false
	err := s.store.read(ctx, func(tx *sql.Tx) error {
		var err error
		usable, err = s.store.usableIn(ctx, tx, workspaceID, integrationID, spaceID)
		if err != nil || !usable {
			return err
		}
		creds, err = s.store.openCredentials(ctx, tx, workspaceID, integrationID)
		return err
	})
	var unreadable unreadableError
	if errors.As(err, &unreadable) {
		return nil, nil
	}
	if err != nil || !usable {
		return nil, err
	}
	if creds.Provider == emailProvider {
		if _, ok := s.smtpConfig(creds); ok {
			return []string{inbound.ChannelEmail}, nil
		}
		return nil, nil
	}
	if creds.Provider == "meta" && creds.Extra["access_token"] != "" && creds.Settings["graph_version"] == MetaGraphVersion && metaPhoneRe.MatchString(creds.Settings["whatsapp_phone_number_id"]) {
		return []string{inbound.ChannelWhatsApp}, nil
	}
	if metaInstagramReplies(creds) {
		return []string{inbound.ChannelInstagram}, nil
	}
	return nil, nil
}
