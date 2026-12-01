package apps

import (
	"context"
	"database/sql"
)

func (s *Service) insertPublicFormTx(ctx context.Context, tx *sql.Tx, publicationID, spaceID, appID int64, screen string, values map[string]any) (int64, error) {
	return s.systemInsertTx(ctx, tx, SystemInsertWrite{Actor: SystemActor{Kind: SystemKindPublication, ID: publicationID}, SpaceID: spaceID, AppID: appID, Action: "publication.submit", publicationScreen: screen}, func(Definition) (map[string]any, []string, error) {
		return values, nil, nil
	})
}
