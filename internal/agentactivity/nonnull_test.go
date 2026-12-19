package agentactivity

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestTheReplyListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	empty, err := w.svc.Report(context.Background(), w.ws, w.ann, "2026-12-01", "2026-12-18")
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
	w.usage(w.bob, w.ws, "2026-12-17", "agent", "pi", 1, 1, nil, nil, 1)
	if err := w.svc.ToolCall(context.Background(), w.ws, w.bob, "read_doc"); err != nil {
		t.Fatal(err)
	}
	w.usage(nil, w.ws, "2026-12-17", "embeddings", "openai", 5, 0, nil, nil, 0)
	nonnull.Require(t, w.report("2026-12-01", "2026-12-18"))
}
