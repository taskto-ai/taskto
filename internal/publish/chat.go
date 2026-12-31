package publish

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
)

const chatPrefix = "chat."

type ChatMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type ChatLink struct {
	Enabled   bool   `json:"enabled"`
	URL       string `json:"url,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Version   int64  `json:"version"`
}

type ChatPreview struct {
	Messages []ChatMessage `json:"messages" apitypes:"nonnull"`
	Proof    string        `json:"proof"`
}

type chatRequest struct {
	Proof        string                     `json:"proof"`
	Version      int64                      `json:"version"`
	PrivateReads conversations.PrivateReads `json:"private_reads"`
}

var changedPreview = apierr.New(http.StatusConflict, apierr.CodeConversationPreviewChanged, "preview changed")

func (s *Service) ChatRoutes(mux *http.ServeMux, accounts *auth.Service, chats *conversations.Service) {
	const base = "/api/workspaces/{workspace}/conversations/{conversation}/publication"
	for _, route := range []string{"GET " + base, "POST " + base + "/preview", "PUT " + base, "DELETE " + base} {
		mux.Handle(route, accounts.RequireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m, _ := auth.MembershipFrom(r.Context())
			id, _ := strconv.ParseInt(r.PathValue("conversation"), 10, 64)
			p, err := chats.PublicSource(r.Context(), m.WorkspaceID, caller(r), id)
			if err != nil {
				reply(w, r, 0, nil, err)
				return
			}
			var req chatRequest
			if r.Method != http.MethodGet && !apierr.ReadJSON(w, r, &req, 1024) {
				return
			}
			result, err := s.chatAction(r.Context(), chats, p, r.Method, req)
			status := http.StatusOK
			if result == nil {
				status = http.StatusNoContent
			}
			reply(w, r, status, result, err)
		})))
	}
}

func (s *Service) chatAction(ctx context.Context, chats *conversations.Service, p conversations.Principal, method string, req chatRequest) (any, error) {
	var preview ChatPreview
	var content []byte
	if method == http.MethodPost || method == http.MethodPut {
		on, err := publicLinks(ctx, s.db, p.Workspace)
		if err != nil {
			return nil, err
		}
		if on != "on" {
			return nil, errPublicOff
		}
		if s.publicURL == "" {
			return nil, errNoPublicURL
		}
		messages, err := chats.PublicText(ctx, p)
		if err != nil {
			return nil, err
		}
		for _, m := range messages {
			preview.Messages = append(preview.Messages, ChatMessage{Role: m.Role, Text: m.Text})
		}
		content, err = json.Marshal(preview.Messages)
		if err != nil {
			return nil, err
		}
	}
	var result any
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := p.CheckSource(ctx, tx); err != nil {
			return err
		}
		if err := mustAdmin(ctx, tx, p.Workspace, p.User, errAdminOnly); err != nil {
			return err
		}
		if method == http.MethodPost || method == http.MethodPut {
			if err := p.CheckPublishable(ctx, tx); err != nil {
				return err
			}
		}
		on, err := publicLinks(ctx, tx, p.Workspace)
		if err != nil {
			return err
		}
		link := ChatLink{Enabled: on == "on" && s.publicURL != ""}
		var hash string
		var sealed []byte
		err = tx.QueryRowContext(ctx, `SELECT version,coalesce(token_hash,''),token_sealed,CASE WHEN token_hash IS NULL THEN '' ELSE updated_at END
    FROM conversation_publications WHERE conversation_id=? AND agent_id=? AND owner_id=? AND workspace_id=?`,
			p.Conversation, p.AgentConversation, p.User, p.Workspace).Scan(&link.Version, &hash, &sealed, &link.UpdatedAt)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if method == http.MethodGet {
			if hash != "" && link.Enabled {
				token, err := s.key.Open(sealed, []byte(hash))
				if err != nil {
					return err
				}
				link.URL = s.link(string(token))
			}
			result = link
			return nil
		}
		if req.Version != link.Version {
			return changedPreview
		}
		action := audit.ConversationWithdrawn
		if method == http.MethodDelete {
			if hash == "" {
				return ErrNotFound
			}
			_, err = tx.ExecContext(ctx, `UPDATE conversation_publications SET version=version+1,token_hash=NULL,token_sealed=NULL,messages=NULL,updated_at=`+now+` WHERE conversation_id=?`, p.Conversation)
			if err != nil {
				return err
			}
		} else {
			if !link.Enabled {
				return errPublicOff
			}
			purpose := fmt.Sprintf("chat preview/%d/%d/%d/%d/%d", p.Workspace, p.User, p.Conversation, p.AgentConversation, link.Version)
			preview.Proof = hex.EncodeToString(s.key.MAC(purpose, content))
			if method == http.MethodPost {
				result = preview
				return nil
			}
			if !hmac.Equal([]byte(req.Proof), []byte(preview.Proof)) {
				return changedPreview
			}
			if err := conversations.ConfirmPrivateReads(ctx, tx, p.Conversation, req.PrivateReads); err != nil {
				return err
			}
			action = audit.ConversationRepublished
			if hash == "" {
				action = audit.ConversationPublished
				_, hash, sealed, err = s.newToken("conversation")
				if err != nil {
					return err
				}
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO conversation_publications
       (conversation_id,agent_id,owner_id,workspace_id,version,token_hash,token_sealed,messages,updated_at)
       VALUES(?,?,?,?,?,?,?,?,`+now+`)
       ON CONFLICT(conversation_id) DO UPDATE SET version=excluded.version,token_hash=excluded.token_hash,
        token_sealed=excluded.token_sealed,messages=excluded.messages,updated_at=excluded.updated_at`,
				p.Conversation, p.AgentConversation, p.User, p.Workspace, link.Version+1, hash, sealed, string(content))
			if err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: p.Workspace, Action: action, TargetType: audit.TargetConversation, Target: p.Conversation})
	})
	return result, err
}

func (s *Service) readChat(w http.ResponseWriter, r *http.Request, token string) {
	var page PublicPage
	page.Kind = "conversation"
	var content string
	err := s.db.QueryRowContext(r.Context(), `SELECT p.messages,p.updated_at FROM conversation_publications p
 JOIN conversations c ON c.id=p.conversation_id AND c.agent_id=p.agent_id AND c.workspace_id=p.workspace_id AND c.owner_id=p.owner_id AND c.trashed_at IS NULL
 AND c.owner_only_scan=0 AND c.owner_only_content=0
 JOIN workspaces w ON w.id=p.workspace_id AND w.public_links='on'
 JOIN memberships m ON m.workspace_id=w.id AND m.user_id=p.owner_id AND m.role=?
 JOIN users u ON u.id=m.user_id AND u.disabled_at IS NULL
 WHERE p.token_hash=?`, auth.RoleAdmin, s.hash(token)).Scan(&content, &page.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		apierr.WriteError(w, ErrNotFound)
		return
	}
	if err != nil || json.Unmarshal([]byte(content), &page.Messages) != nil {
		apierr.Internal(w)
		return
	}
	writeJSON(w, http.StatusOK, page)
}
