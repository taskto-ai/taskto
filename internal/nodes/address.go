package nodes

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/notifications"
)

const (
	addressMemory = 30 * 24 * time.Hour
	addressKeep   = 90 * 24 * time.Hour
	addressCap    = 32
	dayMillis     = int64(24 * time.Hour / time.Millisecond)
)

func (s *Service) noteAddress(ctx context.Context, peer nodePeer, address string) {
	if address == "" || len(address) > 255 {
		return
	}
	err := s.write(ctx, func(tx *sql.Tx) error {
		now := s.now().UnixMilli()
		var seen sql.NullInt64
		var last sql.NullString
		var paired string
		err := tx.QueryRowContext(ctx, `SELECT last_seen_at, last_address, address FROM nodes WHERE id=? AND user_id=? AND `+nodeLive+sameEpochs,
			peer.node, peer.user, peer.epochs.node, peer.epochs.user).Scan(&seen, &last, &paired)
		if err != nil {
			return err
		}
		recent := now - addressMemory.Milliseconds()
		var used sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT last_used FROM node_addresses WHERE node_id=? AND address=?`, peer.node, address).Scan(&used); err != nil && err != sql.ErrNoRows {
			return err
		}
		known := used.Valid && used.Int64 > recent ||
			last.Valid && last.String == address && seen.Valid && seen.Int64 > recent ||
			!seen.Valid && paired == address
		if _, err := tx.ExecContext(ctx, `INSERT INTO node_addresses(node_id,address,last_used) VALUES(?,?,?) ON CONFLICT(node_id,address) DO UPDATE SET last_used=excluded.last_used`, peer.node, address, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM node_addresses WHERE node_id=?1 AND (last_used<?2 OR address NOT IN (SELECT address FROM node_addresses WHERE node_id=?1 ORDER BY last_used DESC LIMIT ?3))`,
			peer.node, now-addressKeep.Milliseconds(), addressCap); err != nil {
			return err
		}
		if known {
			return nil
		}
		var workspace int64
		err = tx.QueryRowContext(ctx, `SELECT g.workspace_id FROM node_workspaces g JOIN workspaces w ON w.id=g.workspace_id AND w.nodes='allowed'
			WHERE g.node_id=? AND g.user_id=? ORDER BY g.workspace_id LIMIT 1`, peer.node, peer.user).Scan(&workspace)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		return notifications.Add(ctx, tx, notifications.Notice{UserID: peer.user, WorkspaceID: workspace, Kind: notifications.KindNodeNewAddress,
			Ref: notifications.Ref{Node: peer.node, Address: address}, DedupeKey: fmt.Sprintf("node:%d:%d", peer.node, now/dayMillis)})
	})
	if err != nil {
		slog.Warn("nodes: a computer's address could not be noted", "node", peer.node, "err", err)
	}
}
