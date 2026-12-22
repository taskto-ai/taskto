package integrations

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/inbound"
)

func replyChannels(t *testing.T, s *Service, workspace, integration, space int64) (channels []string, err error) {
	t.Helper()
	err = s.store.read(context.Background(), func(tx *sql.Tx) error {
		var err error
		channels, err = s.ReplyChannels(context.Background(), tx, workspace, integration, space)
		return err
	})
	return channels, err
}

func TestReplyChannelsAreReadThroughThePublishsTransactionOnAPoolOfOneConnection(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	dbtest.OnOneConnection(t, r.db, func() {
		got, err := replyChannels(t, r.svc, r.ws, r.in.ID, r.space)
		if err != nil || !slices.Equal(got, []string{inbound.ChannelWhatsApp}) {
			t.Errorf("channels %v, error %v", got, err)
		}
	})
}
