package access

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestSpaceAccessRequestsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	endpoint := fmt.Sprintf("/api/workspaces/%d/space-access-requests", w.ws)
	rec := w.owner.do(http.MethodGet, endpoint, nil)
	expect(t, rec, http.StatusOK)
	nonnull.Require(t, decode[SpaceAccessRequestList](t, rec))
}

func TestAppAccessRolesAreNeverNil(t *testing.T) {
	for _, sp := range []Access{None, Read, Write} {
		for _, restricted := range []bool{false, true} {
			for _, roles := range [][]AppRole{nil, {}, {AppReader}, AppRoles} {
				for _, rescue := range []bool{false, true} {
					nonnull.Require(t, appAccess(sp, roles, restricted, rescue))
				}
			}
		}
	}
}
