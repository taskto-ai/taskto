package apps

import (
	"context"
	"database/sql"
)

// insertPublicFormTx is internal groundwork, not public authorization. A future
// route must authenticate the link and apply its access and submission limits in
// the same transaction before calling it. The stored subject binds app and screen.
func (s *Service) insertPublicFormTx(ctx context.Context, tx *sql.Tx, publicationID, spaceID, appID int64, screen string, values map[string]any) (int64, error) {
	return s.systemInsertTx(ctx, tx, SystemInsertWrite{Actor: SystemActor{Kind: SystemKindPublication, ID: publicationID}, SpaceID: spaceID, AppID: appID, Action: "publication.submit", publicationScreen: screen}, func(Definition) (map[string]any, []string, error) {
		return values, nil, nil
	})
}
