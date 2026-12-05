package auth

import (
	"context"
	"database/sql"
	"encoding/json"

	"taskto.ai/taskto/internal/audit"
)

const (
	nodesAllowed = "allowed"
	nodesOff     = "off"
)

func validNodesSwitch(value string) bool { return value == nodesAllowed || value == nodesOff }

func parseNodesSwitch(raw json.RawMessage) (*string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil || !validNodesSwitch(value) {
		return nil, false
	}
	return &value, true
}

func dropNodes(ctx context.Context, tx *sql.Tx, workspace, admin int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT g.node_id, NOT EXISTS (SELECT 1 FROM node_workspaces o WHERE o.node_id = g.node_id AND o.workspace_id <> g.workspace_id)
		FROM node_workspaces g WHERE g.workspace_id = ? ORDER BY g.node_id`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dropped, ended []int64
	for rows.Next() {
		var node int64
		var last bool
		if err := rows.Scan(&node, &last); err != nil {
			return nil, err
		}
		dropped = append(dropped, node)
		if last {
			ended = append(ended, node)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := loseNodes(ctx, tx, ended); err != nil {
		return nil, err
	}
	for _, node := range dropped {
		if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: admin, Action: audit.NodeWorkspacesChanged,
			TargetType: audit.TargetNode, Target: node, Details: audit.Details{"allowed": false}}); err != nil {
			return nil, err
		}
	}
	return ended, nil
}

func loseUserNodes(ctx context.Context, tx *sql.Tx, user int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE users SET node_loss_epoch = node_loss_epoch + 1 WHERE id = ?`, user)
	return err
}

func loseNodes(ctx context.Context, tx *sql.Tx, nodes []int64) error {
	for _, node := range nodes {
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET loss_epoch = loss_epoch + 1 WHERE id = ?`, node); err != nil {
			return err
		}
	}
	return nil
}

func lastGrants(ctx context.Context, tx *sql.Tx, workspace, user int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT g.node_id FROM node_workspaces g
		WHERE g.workspace_id = ? AND g.user_id = ?
		AND NOT EXISTS (SELECT 1 FROM node_workspaces o WHERE o.node_id = g.node_id AND o.workspace_id <> g.workspace_id)
		ORDER BY g.node_id`, workspace, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []int64
	for rows.Next() {
		var node int64
		if err := rows.Scan(&node); err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
	return nodes, rows.Err()
}
