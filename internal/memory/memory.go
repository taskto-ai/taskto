package memory

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

var (
	ErrText          = apierr.New(http.StatusBadRequest, apierr.CodeMemoryText, "a note is one line of 1 to 500 visible characters", apierr.Params{"max": MaxText})
	ErrSecret        = apierr.New(http.StatusUnprocessableEntity, apierr.CodeMemorySecret, "the note holds what looks like a password or key: nothing was saved")
	ErrFull          = apierr.New(http.StatusConflict, apierr.CodeMemoryFull, "there is no room for another note: the person can delete one in Settings, Memory", apierr.Params{"max": MaxNotes})
	ErrTooMany       = apierr.New(http.StatusConflict, apierr.CodeMemoryWaiting, "too many notes already wait for the person's answer")
	ErrOff           = apierr.New(http.StatusConflict, apierr.CodeMemoryOff, "the person has memory turned off: don't offer to remember things")
	ErrNotHere       = apierr.New(http.StatusForbidden, apierr.CodeMemoryNotHere, "notes can only be proposed in a private chat the person started themselves, on a model of the server")
	ErrMailChat      = apierr.New(http.StatusForbidden, apierr.CodeMemoryNotHere, "a chat that has looked at mail or a calendar can't propose a note: the person asks for it in another chat")
	ErrNoteNotFound  = apierr.New(http.StatusNotFound, apierr.CodeMemoryNotFound, "note not found")
	ErrNoteChanged   = apierr.New(http.StatusConflict, apierr.CodeMemoryChanged, "the note is not the one that was shown: read it again")
	ErrAnswered      = apierr.New(http.StatusConflict, apierr.CodeMemoryAnswered, "this note was already answered")
	errNoMembership  = apierr.New(http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
	errNoAgentToKeep = apierr.New(http.StatusConflict, apierr.CodeMemoryAgentGone, "the chat's agent isn't there any more, so the note can't be kept for it alone")
)

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type Person struct {
	Workspace, User int64
}

type Chat struct {
	Person
	Conversation int64
}

type Agent struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

type Source struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

type Note struct {
	ID           int64   `json:"id"`
	Text         string  `json:"text"`
	Version      int64   `json:"version"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
	Agent        *Agent  `json:"agent"`
	Conversation *Source `json:"conversation"`
}

type Memory struct {
	Enabled  bool   `json:"enabled"`
	Notes    []Note `json:"notes" apitypes:"nonnull"`
	MaxNotes int    `json:"max_notes"`
	MaxText  int    `json:"max_text"`
}

type ProposalState string

const (
	Pending  ProposalState = "pending"
	Approved ProposalState = "approved"
	Refused  ProposalState = "refused"
)

type Proposal struct {
	ID      int64         `json:"id"`
	State   ProposalState `json:"state"`
	Text    *string       `json:"text"`
	Note    *Note         `json:"note"`
	Agent   *Agent        `json:"agent"`
	Enabled bool          `json:"enabled"`
	MaxText int           `json:"max_text"`
}

type ChatNote struct {
	Text  *string `json:"text"`
	State string  `json:"state"`
}

type ChatNotes struct {
	Notes []ChatNote `json:"notes" apitypes:"nonnull"`
}

type Service struct {
	db *sql.DB
}

func New(db *sql.DB) *Service { return &Service{db: db} }

const chatWhere = `c.id = ?1 AND ` + privateChat

const privateChat = `c.workspace_id = ?2 AND c.owner_id = ?3
	AND c.memory_ok = 1 AND c.origin IS NULL AND c.tools_held = 0 AND c.trashed_at IS NULL AND c.archived_at IS NULL
	AND c.workspace_id NOT IN (SELECT id FROM suspended_workspaces)
	AND NOT EXISTS (SELECT 1 FROM conversation_members m WHERE m.conversation_id = c.id)
	AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL)`

const enabledWhere = `EXISTS (SELECT 1 FROM memory_settings ms WHERE ms.workspace_id = ?2 AND ms.user_id = ?3 AND ms.enabled = 1)`

func Enabled(ctx context.Context, q Querier, p Person) (bool, error) {
	var on bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memory_settings WHERE workspace_id = ? AND user_id = ? AND enabled = 1)`,
		p.Workspace, p.User).Scan(&on)
	return on, err
}

func inPrivateChat(ctx context.Context, q Querier, c Chat) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations c WHERE `+chatWhere+`)`, c.Conversation, c.Workspace, c.User).Scan(&ok)
	return ok, err
}

func readMailOrCalendar(ctx context.Context, q Querier, conversation int64) (bool, error) {
	var read bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE id = ? AND account_content = 1)`, conversation).Scan(&read)
	return read, err
}

func MayPropose(ctx context.Context, q Querier, c Chat) (bool, error) {
	ok, err := inPrivateChat(ctx, q, c)
	if err != nil || !ok {
		return false, err
	}
	if read, err := readMailOrCalendar(ctx, q, c.Conversation); err != nil || read {
		return false, err
	}
	return Enabled(ctx, q, c.Person)
}

func (s *Service) Propose(ctx context.Context, c Chat, text string) (int64, error) {
	clean, err := Clean(text)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if ok, err := inPrivateChat(ctx, tx, c); err != nil {
			return err
		} else if !ok {
			return ErrNotHere
		}
		if read, err := readMailOrCalendar(ctx, tx, c.Conversation); err != nil {
			return err
		} else if read {
			return ErrMailChat
		}
		if on, err := Enabled(ctx, tx, c.Person); err != nil {
			return err
		} else if !on {
			return ErrOff
		}
		if err := room(ctx, tx, c.Person, clean, 0); err != nil {
			return err
		}
		var inChat, mine int
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(conversation_id = ?), 0), count(*) FROM memory_proposals
			WHERE workspace_id = ? AND user_id = ? AND state = 'pending'`, c.Conversation, c.Workspace, c.User).Scan(&inChat, &mine); err != nil {
			return err
		}
		if inChat >= maxInChat || mine >= maxPerPerson {
			return ErrTooMany
		}
		return tx.QueryRowContext(ctx, `INSERT INTO memory_proposals (workspace_id, user_id, conversation_id, agent_profile_id, text)
			VALUES (?1, ?2, ?3, (SELECT profile_id FROM conversation_agents WHERE conversation_id = ?3), ?4) RETURNING id`,
			c.Workspace, c.User, c.Conversation, clean).Scan(&id)
	})
	return id, err
}

func room(ctx context.Context, q Querier, p Person, text string, instead int64) error {
	var count, bytes int
	if err := q.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(length(CAST(text AS BLOB))), 0) FROM memory_notes
		WHERE workspace_id = ? AND user_id = ? AND id <> ?`, p.Workspace, p.User, instead).Scan(&count, &bytes); err != nil {
		return err
	}
	if count >= MaxNotes || bytes+len(text) > MaxBytes {
		return ErrFull
	}
	return nil
}

const noteColumns = `n.id, n.text, n.version, n.created_at, n.updated_at, n.agent_profile_id, coalesce(` + agentTitle + `, ''), c.id, coalesce(c.title, '')`

const agentTitle = `(SELECT p.title FROM agent_profiles p WHERE p.id = n.agent_profile_id AND (p.scope = 'workspace'
	OR (p.scope = 'user' AND p.user_id = n.user_id)
	OR (p.scope = 'space' AND EXISTS (SELECT 1 FROM space_members sm WHERE sm.space_id = p.space_id AND sm.user_id = n.user_id))))`

const noteFrom = `FROM memory_notes n LEFT JOIN conversations c ON c.id = n.conversation_id AND c.owner_id = n.user_id AND c.trashed_at IS NULL`

func scanNote(row interface{ Scan(...any) error }) (Note, error) {
	var n Note
	var agent, chat sql.NullInt64
	var agentName, chatTitle string
	err := row.Scan(&n.ID, &n.Text, &n.Version, &n.CreatedAt, &n.UpdatedAt, &agent, &agentName, &chat, &chatTitle)
	if agent.Valid {
		n.Agent = &Agent{ID: agent.Int64, Title: agentName}
	}
	if chat.Valid {
		n.Conversation = &Source{ID: chat.Int64, Title: chatTitle}
	}
	return n, err
}

func Notes(ctx context.Context, q Querier, p Person) ([]Note, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+noteColumns+` `+noteFrom+` WHERE n.workspace_id = ? AND n.user_id = ? ORDER BY n.id DESC`, p.Workspace, p.User)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Note{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func note(ctx context.Context, q Querier, p Person, id int64) (Note, error) {
	n, err := scanNote(q.QueryRowContext(ctx, `SELECT `+noteColumns+` `+noteFrom+` WHERE n.id = ? AND n.workspace_id = ? AND n.user_id = ?`, id, p.Workspace, p.User))
	if errors.Is(err, sql.ErrNoRows) {
		return Note{}, ErrNoteNotFound
	}
	return n, err
}

func (s *Service) Get(ctx context.Context, p Person) (Memory, error) {
	out := Memory{MaxNotes: MaxNotes, MaxText: MaxText}
	err := s.inReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		if out.Enabled, err = Enabled(ctx, tx, p); err != nil {
			return err
		}
		out.Notes, err = Notes(ctx, tx, p)
		return err
	})
	return out, err
}

func stillMember(ctx context.Context, tx *sql.Tx, p Person) error {
	_, member, err := auth.MemberRole(ctx, tx, p.Workspace, p.User)
	if err == nil && !member {
		return errNoMembership
	}
	return err
}

func Switch(ctx context.Context, tx *sql.Tx, p Person, on bool) error {
	if err := stillMember(ctx, tx, p); err != nil {
		return err
	}
	was, err := Enabled(ctx, tx, p)
	if err != nil || was == on {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO memory_settings (workspace_id, user_id, enabled) VALUES (?, ?, ?)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET enabled = excluded.enabled, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`,
		p.Workspace, p.User, on); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: p.Workspace, Actor: p.User, Action: audit.MemorySwitched,
		TargetType: audit.TargetUser, Target: p.User, Details: audit.Details{"on": on}})
}

func Edit(ctx context.Context, tx *sql.Tx, p Person, id, version int64, text string) error {
	clean, err := Clean(text)
	if err != nil {
		return err
	}
	if err := stillMember(ctx, tx, p); err != nil {
		return err
	}
	now, err := note(ctx, tx, p, id)
	if err != nil {
		return err
	}
	if now.Version != version {
		return ErrNoteChanged
	}
	if now.Text == clean {
		return nil
	}
	if err := room(ctx, tx, p, clean, id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE memory_notes SET text = ?, version = version + 1, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE id = ? AND version = ?`, clean, id, version)
	if err != nil {
		return err
	}
	return noteChange(ctx, tx, p, audit.MemoryNoteChanged, nil)
}

func noteChange(ctx context.Context, tx *sql.Tx, p Person, action string, d audit.Details) error {
	return audit.Record(ctx, tx, audit.Event{Workspace: p.Workspace, Actor: p.User, Action: action,
		TargetType: audit.TargetUser, Target: p.User, Details: d})
}

func noteRemoval(ctx context.Context, tx *sql.Tx, p Person, res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	return noteChange(ctx, tx, p, audit.MemoryNotesRemoved, audit.Details{"notes": n})
}

func Delete(ctx context.Context, tx *sql.Tx, p Person, id, version int64) error {
	now, err := note(ctx, tx, p, id)
	if err != nil {
		return err
	}
	if now.Version != version {
		return ErrNoteChanged
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM memory_notes WHERE id = ? AND version = ? AND workspace_id = ? AND user_id = ?`, id, version, p.Workspace, p.User)
	if err != nil {
		return err
	}
	return noteRemoval(ctx, tx, p, res)
}

func DeleteAll(ctx context.Context, tx *sql.Tx, p Person) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM memory_notes WHERE workspace_id = ? AND user_id = ?`, p.Workspace, p.User)
	if err != nil {
		return err
	}
	return noteRemoval(ctx, tx, p, res)
}

type proposalRow struct {
	Proposal
	conversation int64
	note         sql.NullInt64
}

func proposal(ctx context.Context, q Querier, p Person, id int64) (proposalRow, error) {
	r := proposalRow{Proposal: Proposal{ID: id, MaxText: MaxText}}
	var agent sql.NullInt64
	var title string
	err := q.QueryRowContext(ctx, `SELECT r.state, r.text, r.note_id, r.conversation_id, r.agent_profile_id, coalesce(a.title, '')
		FROM memory_proposals r JOIN conversations c ON c.id = r.conversation_id AND c.owner_id = r.user_id AND c.trashed_at IS NULL
		LEFT JOIN conversation_agents a ON a.conversation_id = c.id
		WHERE r.id = ? AND r.workspace_id = ? AND r.user_id = ?`, id, p.Workspace, p.User).
		Scan(&r.State, &r.Text, &r.note, &r.conversation, &agent, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return proposalRow{}, ErrNoteNotFound
	}
	if agent.Valid {
		r.Agent = &Agent{ID: agent.Int64, Title: title}
	}
	return r, err
}

func (s *Service) Proposal(ctx context.Context, p Person, id int64) (Proposal, error) {
	var out proposalRow
	err := s.inReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		if out, err = proposal(ctx, tx, p, id); err != nil {
			return err
		}
		if out.Enabled, err = Enabled(ctx, tx, p); err != nil || !out.note.Valid {
			return err
		}
		n, err := note(ctx, tx, p, out.note.Int64)
		out.Note = &n
		return err
	})
	return out.Proposal, err
}

type Approval struct {
	Proposed  string `json:"proposed"`
	Text      string `json:"text"`
	AgentOnly bool   `json:"agent_only"`
}

func Approve(ctx context.Context, tx *sql.Tx, p Person, id int64, a Approval) error {
	clean, err := Clean(a.Text)
	if err != nil {
		return err
	}
	if err := stillMember(ctx, tx, p); err != nil {
		return err
	}
	r, err := proposal(ctx, tx, p, id)
	if err != nil {
		return err
	}
	if r.State != Pending || r.Text == nil {
		return ErrAnswered
	}
	if *r.Text != a.Proposed {
		return ErrNoteChanged
	}
	if ok, err := inPrivateChat(ctx, tx, Chat{Person: p, Conversation: r.conversation}); err != nil {
		return err
	} else if !ok {
		return ErrNotHere
	}
	if on, err := Enabled(ctx, tx, p); err != nil {
		return err
	} else if !on {
		return ErrOff
	}
	if err := room(ctx, tx, p, clean, 0); err != nil {
		return err
	}
	var agent *int64
	if a.AgentOnly {
		if r.Agent == nil {
			return errNoAgentToKeep
		}
		agent = &r.Agent.ID
	}
	var saved int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO memory_notes (workspace_id, user_id, agent_profile_id, conversation_id, text) VALUES (?, ?, ?, ?, ?) RETURNING id`,
		p.Workspace, p.User, agent, r.conversation, clean).Scan(&saved); err != nil {
		return err
	}
	if err := noteChange(ctx, tx, p, audit.MemoryNoteSaved, nil); err != nil {
		return err
	}
	return answer(ctx, tx, id, Approved, &saved)
}

func Refuse(ctx context.Context, tx *sql.Tx, p Person, id int64) error {
	r, err := proposal(ctx, tx, p, id)
	if err != nil {
		return err
	}
	if r.State != Pending {
		return ErrAnswered
	}
	return answer(ctx, tx, id, Refused, nil)
}

func answer(ctx context.Context, tx *sql.Tx, id int64, state ProposalState, note *int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE memory_proposals SET state = ?, text = NULL, note_id = ? WHERE id = ? AND state = 'pending'`, state, note, id)
	return err
}

func (s *Service) inTx(ctx context.Context, act func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := act(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) inReadTx(ctx context.Context, read func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	return read(tx)
}
