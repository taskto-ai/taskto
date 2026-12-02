package apps

import (
	"context"
	"database/sql"
	"errors"
)

// replyReceipt reads the destination exclusively from the inbound receipt. The
// editable fields are assertions, never selectors. Multiple receipts are refused:
// an ambiguous record must not silently select a destination.
func replyReceipt(ctx context.Context, q queryer, appID, integrationID, recordID int64, to, channel string) (string, string, error) {
	rows, err := q.QueryContext(ctx, `SELECT reply_to, channel FROM app_message_receipts
  WHERE app_id = ? AND integration_id = ? AND row_id = ? LIMIT 2`, appID, integrationID, recordID)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	var address, receivedChannel string
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", "", err
		}
		return "", "", sql.ErrNoRows
	}
	if err := rows.Scan(&address, &receivedChannel); err != nil {
		return "", "", err
	}
	if rows.Next() {
		return "", "", errReplyReceipt
	}
	if err := rows.Err(); err != nil {
		return "", "", err
	}
	if address != to || receivedChannel != channel {
		return "", "", errReplyReceipt
	}
	return address, receivedChannel, nil
}

var errReplyReceipt = errors.New("message receipt does not match")
