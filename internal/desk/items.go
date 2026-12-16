package desk

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/knowledge"
)

type DeskTarget struct {
	Space        int64  `json:"space,omitempty"`
	Folder       string `json:"folder,omitempty"`
	App          int64  `json:"app,omitempty"`
	Conversation int64  `json:"conversation,omitempty"`
}

type DeskItem struct {
	Personal bool        `json:"personal,omitempty"`
	ID       int64       `json:"id"`
	Target   *DeskTarget `json:"target,omitempty"`
	Title    string      `json:"title,omitempty"`
}

type DeskItems struct {
	Color string     `json:"color"`
	Items []DeskItem `json:"items" apitypes:"nonnull"`
}

type DeskEdit struct {
	Add    *DeskTarget `json:"add,omitempty"`
	Remove int64       `json:"remove,omitempty"`
	Color  *string     `json:"color,omitempty"`
}

const maxItems = 200

var errFull = errors.New("desk is full")

func (v DeskTarget) title(ctx context.Context, checker *access.Checker, tx *sql.Tx, workspace, user int64) (string, error) {
	if v.Conversation > 0 && v.Space == 0 && v.App == 0 && v.Folder == "" {
		return conversations.ReadableTitleTx(ctx, tx, workspace, user, v.Conversation)
	}
	if v.Conversation != 0 || v.Space <= 0 || v.App < 0 || (v.App == 0) == (v.Folder == "") {
		return "", ErrNotFound
	}

	sp, err := checker.Check(ctx, user, v.Space)
	if err != nil {
		return "", err
	}
	if sp.WorkspaceID != workspace {
		return "", ErrNotFound
	}
	if v.App > 0 {
		_, a, title, err := checker.AppNamed(ctx, user, v.Space, v.App)
		if err != nil {
			return "", err
		}
		if !a.View {
			return "", ErrNotFound
		}
		return title, nil
	}
	if knowledge.CheckPath(v.Folder) != nil {
		return "", ErrNotFound
	}
	return sp.Name, nil
}

func (s *Service) titleFor(ctx context.Context, tx *sql.Tx, workspace, user int64, v DeskTarget) (string, error) {
	title, err := v.title(ctx, s.spaces.On(tx), tx, workspace, user)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, access.ErrNotFound) || errors.Is(err, access.ErrAppNotFound) {
		return "", ErrNotFound
	}
	return title, err
}

func (s *Service) editItems(ctx context.Context, tx *sql.Tx, workspace, user, id int64, edit DeskEdit) error {
	switch {
	case edit.Color != nil && edit.Add == nil && edit.Remove == 0 && slices.Contains([]string{"", "blue", "green", "orange", "red"}, *edit.Color):
		_, err := tx.ExecContext(ctx, "UPDATE desks SET color=? WHERE id=?", *edit.Color, id)
		return err
	case edit.Remove > 0 && edit.Add == nil && edit.Color == nil:
		_, err := tx.ExecContext(ctx, "DELETE FROM desk_items WHERE desk_id=? AND id=?", id, edit.Remove)
		return err
	case edit.Add != nil && edit.Remove == 0 && edit.Color == nil:
		v := *edit.Add
		if _, err := s.titleFor(ctx, tx, workspace, user, v); err != nil {
			return err
		}
		if v.Folder != "" {
			var kind string
			if err := tx.QueryRowContext(ctx, "SELECT kind FROM spaces WHERE id=?", v.Space).Scan(&kind); err != nil {
				return err
			}
			if !folderRouteFits(workspace, v.Space, v.Folder, kind == string(access.Private)) {
				return invalid("invalid_folder")
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO desk_items(desk_id,space_id,folder,app_id,conversation_id)
 VALUES(?,nullif(?,0),?,nullif(?,0),nullif(?,0)) ON CONFLICT DO NOTHING`, id, v.Space, v.Folder, v.App, v.Conversation)
		if err != nil {
			return err
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM desk_items WHERE desk_id=?", id).Scan(&count); err != nil {
			return err
		}
		if count > maxItems {
			return errFull
		}
		return nil
	default:
		return ErrNotFound
	}
}

func (s *Service) readItems(ctx context.Context, tx *sql.Tx, workspace, user, id int64) (DeskItems, error) {
	out := DeskItems{Items: []DeskItem{}}
	if err := tx.QueryRowContext(ctx, "SELECT color FROM desks WHERE id=? AND workspace_id=? AND user_id=? AND name<>''", id, workspace, user).Scan(&out.Color); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return out, ErrNotFound
		}
		return out, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,ifnull(space_id,0),folder,ifnull(app_id,0),ifnull(conversation_id,0), EXISTS (SELECT 1 FROM spaces WHERE id=desk_items.space_id AND kind='private') FROM desk_items WHERE desk_id=? ORDER BY id DESC`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item DeskItem
		var v DeskTarget
		if err := rows.Scan(&item.ID, &v.Space, &v.Folder, &v.App, &v.Conversation, &item.Personal); err != nil {
			return out, err
		}
		title, err := s.titleFor(ctx, tx, workspace, user, v)
		if err == nil {
			item.Title = title
			item.Target = &v
		} else if errors.Is(err, ErrNotFound) {
			item.Personal = false
		} else {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

func (s *Service) items(ctx context.Context, workspace, user, id int64, edit *DeskEdit) (DeskItems, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: edit == nil})
	if err != nil {
		return DeskItems{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if edit != nil {
		d, err := getByIDWith(ctx, tx, workspace, user, id)
		if err != nil {
			return DeskItems{}, err
		}
		if d.Name == "" {
			return DeskItems{}, ErrMain
		}
		if err := s.editItems(ctx, tx, workspace, user, id, *edit); err != nil {
			return DeskItems{}, err
		}
		return DeskItems{}, tx.Commit()
	}
	return s.readItems(ctx, tx, workspace, user, id)
}

func (s *Service) handleItems(w http.ResponseWriter, r *http.Request) {
	id, ok := parseDesk(w, r)
	if !ok {
		return
	}
	var edit *DeskEdit
	if r.Method == http.MethodPost {
		edit = &DeskEdit{}
		if !decodeBody(w, r, edit, 4096) {
			return
		}
	}
	user, workspace := deskCaller(r)
	out, err := s.items(r.Context(), workspace, user, id, edit)
	if errors.Is(err, errFull) {
		apierr.Write(w, http.StatusConflict, apierr.CodeDeskFull, "desk is full", apierr.Params{"max": maxItems})
		return
	}
	if err != nil {
		writeNamedError(w, r, err)
		return
	}
	if edit != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

const (
	personalRoot = "attachments/.personal"
	chatUploads  = "attachments"
)

var personalDayFolder = regexp.MustCompile(`^attachments/[0-9]{4}-[0-9]{2}-[0-9]{2}(/|$)`)

func isPersonalPath(folder string) bool {
	return folder == personalRoot || strings.HasPrefix(folder, personalRoot+"/") || personalDayFolder.MatchString(folder)
}

func encodeComponent(s string) string {
	const unreserved = "-_.!~*'()"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(unreserved, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

func folderRouteFits(workspace, space int64, folder string, personal bool) bool {
	prefix := "/w/" + strconv.FormatInt(workspace, 10) + "/"
	if personal && (isPersonalPath(folder) || folder == chatUploads) {
		if folder == personalRoot {
			return validRoute(workspace, prefix+"files")
		}
		return validRoute(workspace, prefix+"files/"+encodeComponent("folder:"+folder))
	}
	return validRoute(workspace, prefix+"knowledge/"+encodeComponent("folder:"+strconv.FormatInt(space, 10)+":"+folder))
}
