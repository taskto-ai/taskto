package msgsend

import (
	"context"
	"database/sql"
)

type ChannelLister interface {
	ReplyChannels(ctx context.Context, tx *sql.Tx, workspaceID, integrationID, spaceID int64) ([]string, error)
}
