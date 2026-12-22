package integrations

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/inbound"
)

func (s *Service) ReplyChannels(ctx context.Context, tx *sql.Tx, workspaceID, integrationID, spaceID int64) ([]string, error) {
	usable, err := s.store.usableIn(ctx, tx, workspaceID, integrationID, spaceID)
	if err != nil || !usable {
		return nil, err
	}
	creds, err := s.store.openCredentials(ctx, tx, workspaceID, integrationID)
	var unreadable unreadableError
	if errors.As(err, &unreadable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if creds.Provider == emailProvider {
		if _, ok := s.smtpConfig(creds); ok {
			return []string{inbound.ChannelEmail}, nil
		}
		return nil, nil
	}
	return metaReplyChannels(creds), nil
}

func metaReplyChannels(creds Credentials) []string {
	var channels []string
	if creds.Provider == "meta" && creds.Extra["access_token"] != "" && creds.Settings["graph_version"] == MetaGraphVersion && metaPhoneRe.MatchString(creds.Settings["whatsapp_phone_number_id"]) {
		channels = append(channels, inbound.ChannelWhatsApp)
	}
	if metaInstagramReplies(creds) {
		channels = append(channels, inbound.ChannelInstagram)
	}
	return channels
}
