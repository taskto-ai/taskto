package dictation

import (
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/egress"
)

func TestStatusListsAreNeverNil(t *testing.T) {
	e := newEnv(t, nil, egress.Policy{})
	owner, ws := e.setup()
	nonnull.Require(t, decode[StatusReply](t, owner.do(http.MethodGet, route(ws, ""), nil)))
}
