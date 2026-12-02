package msgsend

import "context"

type ChannelLister interface {
	ReplyChannels(ctx context.Context, workspaceID, integrationID, spaceID int64) ([]string, error)
}
