package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/cliworker"
)

func (s *Service) SetTemplateName(f func(context.Context, *sql.Tx, string, bool) string) {
	s.templateName = f
}

type CLIQuestion struct {
	cliworker.PermissionRequest
	Action *PermissionAction `json:"action,omitempty"`
}

type PermissionAction struct {
	Kind      string `json:"kind"`
	Name      string `json:"name,omitempty"`
	To        string `json:"to,omitempty"`
	Space     string `json:"space,omitempty"`
	Personal  bool   `json:"personal,omitempty"`
	Board     string `json:"board,omitempty"`
	Column    string `json:"column,omitempty"`
	Operation string `json:"operation,omitempty"`
}

type permissionArgs struct {
	Space       int64   `json:"space_id"`
	Destination int64   `json:"destination_space_id"`
	Board       int64   `json:"board_id"`
	Card        int64   `json:"card_id"`
	App         int64   `json:"app_id"`
	Title       string  `json:"title"`
	Name        string  `json:"name"`
	Column      string  `json:"column"`
	Archived    *bool   `json:"archived"`
	Reason      *string `json:"reason"`
	BlockedBy   []int64 `json:"blocked_by"`
	Path        string  `json:"path"`
	From        string  `json:"from"`
	To          string  `json:"to"`
	BaseVersion string  `json:"base_version"`
	Action      string  `json:"action"`
	Template    string  `json:"template_id"`
	Gallery     string  `json:"gallery_id"`
}

func (a permissionArgs) action(tool string) *PermissionAction {
	p := &PermissionAction{Kind: tool}
	switch tool {
	case "create_card":
		p.Name, p.Column = a.Title, a.Column
		if p.Column == "" {
			p.Column = "backlog"
		}
	case "move_card", "restore_card":
		p.Column = a.Column
	case "update_card":
		p.To = a.Title
	case "set_blocked":
		if a.Reason == nil && len(a.BlockedBy) == 0 {
			p.Kind = "unblock_card"
		}
	case "archive_card", "comment_card", "publish_app":
	case "create_board", "create_app", "install_app_template", "install_gallery_app":
		p.Name = a.Name
	case "update_board", "update_app":
		p.To = a.Name
		if a.Archived != nil {
			if *a.Archived {
				p.Kind = strings.Replace(tool, "update", "archive", 1)
			} else {
				p.Kind = strings.Replace(tool, "update", "restore", 1)
			}
		}
	case "duplicate_app":
		p.To = a.Name
	case "run_app_action":
		p.Operation = a.Action
	case "write_doc":
		p.Name = a.Path
		if a.BaseVersion == "" {
			p.Kind = "create_doc"
		}
	case "delete_doc", "restore_doc":
		p.Name = a.Path
	case "move_doc":
		p.Name, p.To = a.From, a.To
	default:
		return nil
	}
	return p
}

func (s *Service) permissionAction(ctx context.Context, workspace, user int64, q cliworker.PermissionRequest) *PermissionAction {
	tool, input := q.TasktoInput()
	var a permissionArgs
	if tool == "" || json.Unmarshal(input, &a) != nil || a.Space <= 0 {
		return nil
	}
	p := a.action(tool)
	if p == nil {
		return nil
	}
	err := s.access.Snapshot(ctx, func(check *access.Checker, tx *sql.Tx) error {
		sp, err := check.Check(ctx, user, a.Space)
		if err != nil || sp.WorkspaceID != workspace {
			return access.ErrNotFound
		}
		switch tool {
		case "create_card":
			return tx.QueryRowContext(ctx, "SELECT name FROM boards WHERE space_id = ? AND id = ?", sp.ID, a.Board).Scan(&p.Board)
		case "update_card", "move_card", "comment_card", "archive_card", "restore_card", "set_blocked":
			var previous string
			err = tx.QueryRowContext(ctx, `SELECT b.name, c.title, coalesce(c.archived_from, '')
				FROM boards b JOIN cards c ON c.board_id = b.id
				WHERE b.space_id = ? AND b.id = ? AND c.id = ?`, sp.ID, a.Board, a.Card).Scan(&p.Board, &p.Name, &previous)
			if tool == "restore_card" && p.Column == "" {
				p.Column = previous
			}
			return err
		case "install_app_template", "install_gallery_app":
			if strings.TrimSpace(p.Name) == "" && s.templateName != nil {
				if tool == "install_gallery_app" {
					p.Name = s.templateName(ctx, tx, a.Gallery, true)
				} else {
					p.Name = s.templateName(ctx, tx, a.Template, false)
				}
			}
		case "update_board":
			err = tx.QueryRowContext(ctx, "SELECT name FROM boards WHERE space_id = ? AND id = ?", sp.ID, a.Board).Scan(&p.Name)
		case "update_app", "publish_app", "duplicate_app", "run_app_action":
			_, rights, name, lookup := check.AppNamed(ctx, user, sp.ID, a.App)
			if lookup != nil || !rights.View {
				return access.ErrNotFound
			}
			p.Name = name
			if tool == "duplicate_app" && a.Destination != 0 {
				sp, err = check.Check(ctx, user, a.Destination)
				if err != nil || sp.WorkspaceID != workspace {
					return access.ErrNotFound
				}
			}
		}
		p.Space, p.Personal = sp.Name, sp.Kind == access.Private
		return err
	})
	if err != nil {
		return a.action(tool)
	}
	return p
}
