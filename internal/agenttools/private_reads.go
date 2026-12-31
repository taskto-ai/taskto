package agenttools

import (
	"context"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/conversations"
)

var returnsNothingRead = map[string]bool{
	"list_members":              true,
	"list_integrations":         true,
	"write_doc":                 true,
	"move_doc":                  true,
	"delete_doc":                true,
	"restore_doc":               true,
	"create_board":              true,
	"create_card":               true,
	"comment_card":              true,
	"create_app":                true,
	"install_gallery_app":       true,
	"install_app_template":      true,
	"publish_app":               true,
	"declare_record_collection": true,
	"create_record":             true,
	"delete_record":             true,
	"open_in_app":               true,
}

func (c *call) found(spaces []access.Space, space int64) {
	c.gotPrivate = c.gotPrivate || slices.ContainsFunc(spaces, func(sp access.Space) bool {
		return sp.ID == space && sp.Kind == access.Private
	})
}

func (s *Service) notePrivateRead(ctx context.Context, c *call, name string) error {
	if !c.gotPrivate || c.Conversation == 0 || returnsNothingRead[name] {
		return nil
	}
	return conversations.NotePrivateReads(ctx, s.o.DB, c.Conversation, conversations.PrivateReadsRead)
}
