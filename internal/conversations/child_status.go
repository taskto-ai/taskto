package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
)

type ChildQuestion struct {
	Text    string   `json:"text"`
	Options []string `json:"options,omitempty"`
}

type ChildStatus struct {
	ID           int64          `json:"id"`
	Conversation int64          `json:"conversation,omitempty"`
	Delegation   int64          `json:"delegation"`
	AnswerEntry  int64          `json:"answer_entry,omitempty"`
	Joined       bool           `json:"joined"`
	Round        int64          `json:"round"`
	Title        string         `json:"title"`
	State        string         `json:"state"`
	Space        int64          `json:"space"`
	Folder       string         `json:"folder,omitempty"`
	Reply        string         `json:"reply,omitempty"`
	CLI          string         `json:"cli,omitempty"`
	Account      string         `json:"account,omitempty"`
	Result       string         `json:"result,omitempty"`
	Question     *ChildQuestion `json:"question,omitempty"`
	Files        []string       `json:"files,omitempty"`
	Disposition  string         `json:"disposition,omitempty"`
}

func (c *ChildStatus) dropText() {
	c.Reply, c.Question, c.Files = "", nil, nil
}

func (c ChildStatus) carriesText() bool {
	return c.Reply != "" || c.Question != nil || len(c.Files) > 0
}

const (
	childShared   = "shared"
	childWithheld = "withheld"
	childNotReady = "not_ready"
	childGone     = "gone"
)

type Family struct {
	Parent   int64                 `json:"parent,omitempty"`
	Children []ChildStatus         `json:"children"`
	Accounts []AllowedChildAccount `json:"accounts,omitempty"`
}

func (s *Service) familyMember(ctx context.Context, tx *sql.Tx, p Principal, id int64) (childRun, error) {
	r, err := s.loadChild(ctx, tx, schedule.Job{UserID: p.User, WorkspaceID: p.Workspace}, id)
	if err != nil || r.parent != p {
		return r, ErrInactive
	}
	return r, s.childEligible(ctx, tx, r)
}

func (s *Service) Children(ctx context.Context, p Principal, ids []int64) (Family, error) {
	f := Family{Children: []ChildStatus{}}
	if s.childAccess == nil {
		return f, ErrInactive
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return f, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := privatePrincipal(ctx, tx, p); err != nil {
		return f, err
	}
	var parent Principal
	parent.User, parent.Workspace = p.User, p.Workspace
	var job int64
	err = tx.QueryRowContext(ctx, `SELECT b.id,b.parent_id,b.parent_agent FROM conversations c JOIN conversation_children b ON c.origin='child:'||b.id
 WHERE c.id=? AND c.origin_kind='child' AND b.disposition<>'adopted'`, p.Conversation).Scan(&job, &parent.Conversation, &parent.AgentConversation)
	if err == nil {
		if _, err := s.familyMember(ctx, tx, parent, job); err == nil {
			f.Parent = parent.Conversation
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return f, err
	}
	explicit := len(ids) > 0
	if !explicit {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM conversation_children WHERE parent_id=? ORDER BY (`+childOpen+`) DESC,id DESC LIMIT 128`, p.Conversation)
		if err != nil {
			return f, err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return f, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return f, err
		}
	}
	holdsAccount, err := HoldsAccountContent(ctx, tx, p.Conversation)
	if err != nil {
		return f, err
	}
	for _, id := range ids {
		r, err := s.familyMember(ctx, tx, p, id)
		if explicit && errors.Is(err, ErrShared) {
			f.Children = append(f.Children, ChildStatus{ID: id, Conversation: r.child.Conversation, Title: r.start.Title, State: childShared, Space: r.start.Origin.SpaceID})
			continue
		}
		if err != nil {
			if !explicit && (errors.Is(err, ErrInactive) || errors.Is(err, access.ErrNotFound)) {
				continue
			}
			return Family{}, err
		}
		c := ChildStatus{ID: id, Conversation: r.child.Conversation, Title: r.start.Title, State: r.state, Space: r.start.Origin.SpaceID}
		if explicit && !holdsAccount && c.Conversation != 0 {
			held, err := HoldsAccountContent(ctx, tx, c.Conversation)
			if err != nil {
				return Family{}, err
			}
			if held {
				c.State = childWithheld
				f.Children = append(f.Children, c)
				continue
			}
		}
		if r.coding() {
			c.CLI = strings.TrimPrefix(r.start.Model.Provider, providers.CLIProviderPrefix)
			if !explicit {
				c.Account = r.start.Model.Account
			}
		}
		var question, files string
		err = tx.QueryRowContext(ctx, `SELECT coalesce(d.id,0),coalesce(d.answer_entry,0),coalesce(d.joined,0),b.round,b.target,b.reply,b.result,b.question,b.disposition,
    (SELECT json_group_array(path) FROM conversation_child_files WHERE child=b.id)
    FROM conversation_children b LEFT JOIN conversation_delegations d ON d.id=b.delegation WHERE b.id=?`, id).
			Scan(&c.Delegation, &c.AnswerEntry, &c.Joined, &c.Round, &c.Folder, &c.Reply, &c.Result, &question, &c.Disposition, &files)
		if err != nil {
			return f, err
		}
		if err := json.Unmarshal([]byte(files), &c.Files); err != nil {
			return f, err
		}
		if r.waiting && r.state == "running" {
			c.State = childAsksOwner
			if err := json.Unmarshal([]byte(question), &c.Question); err != nil {
				return f, err
			}
		}
		if c.Conversation == 0 && c.carriesText() {
			c.dropText()
			if explicit {
				c.State = childGone
			}
		}
		f.Children = append(f.Children, c)
	}
	return f, nil
}

func (s *Service) ReceiveChildren(ctx context.Context, p Principal, f Family) (notReady int, err error) {
	sources := make([]int64, 0, len(f.Children))
	for _, c := range f.Children {
		if c.Conversation != 0 && c.carriesText() {
			sources = append(sources, c.Conversation)
		}
	}
	got, err := s.ReceiveText(ctx, p, sources...)
	if err == nil && got.Refused {
		err = ErrShared
	}
	if err != nil {
		return 0, err
	}
	for i, c := range f.Children {
		if slices.Contains(got.Unsettled, c.Conversation) {
			f.Children[i] = ChildStatus{ID: c.ID, Conversation: c.Conversation, Round: c.Round, Title: c.Title, State: childNotReady, Space: c.Space}
			notReady++
		}
	}
	return notReady, nil
}

func (s *Service) handleChildren(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	f, err := s.Children(r.Context(), principalOf(r, c), nil)
	if err != nil {
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return
	}
	s.MarkPermissionWaits(r.Context(), principalOf(r, c), f)
	if f.Accounts, err = s.allowedChildAccounts(r.Context(), principalOf(r, c)); err != nil {
		serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, f)
}
