package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	KindAssistantRequest      = "assistant_request"
	KindCardAssigned          = "card_assigned"
	KindCardComment           = "card_comment"
	KindCardMention           = "card_mention"
	KindDocumentMention       = "document_mention"
	KindAppEffectFailed       = "app_effect_failed"
	KindAppReminder           = "app_reminder"
	KindAppScheduleFailed     = "app_schedule_failed"
	KindCardDue               = "card_due"
	KindCardOverdue           = "card_overdue"
	KindMailboxLoginRefused   = "mailbox_login_refused"
	KindMailboxStalled        = "mailbox_stalled"
	KindApprovalRequested     = "approval_requested"
	KindIntegrationEvent      = "integration_event"
	KindLimitWaitEnded        = "limit_wait_ended"
	KindRoutineFinished       = "routine_finished"
	KindRoutineFailed         = "routine_failed"
	KindRoutineDisabled       = "routine_disabled"
	KindBudgetReached         = "budget_reached"
	KindBudgetMemberReached   = "budget_member_reached"
	KindChanged               = "changed"
	KindConversationMention   = "conversation_mention"
	KindConversationReminder  = "conversation_reminder"
	KindConversationNote      = "conversation_note"
	KindConversationShared    = "conversation_shared"
	KindConversationHeldParts = "conversation_held_parts"
	KindGalleryReviewed       = "gallery_reviewed"
	KindPublicationForm       = "publication_form"
	KindNodeWake              = "node_wake"
	KindNodeNewAddress        = "node_new_address"
	KindSignInFound           = "sign_in_found"
)

const (
	MaxSubscriptions = 20
	MaxListed        = 50
	DefaultListed    = 30
	keepRead         = 90 * 24 * time.Hour
	keepAll          = 180 * 24 * time.Hour
	perUser          = 500
)

const timeFormat = "2006-01-02T15:04:05.000Z"

type Ref struct {
	Submission          int64  `json:"submission,omitempty"`
	Approval            int64  `json:"approval,omitempty"`
	ApprovalType        string `json:"approval_type,omitempty"`
	Routine             int64  `json:"routine,omitempty"`
	Run                 int64  `json:"run,omitempty"`
	Space               int64  `json:"space,omitempty"`
	Thread              int64  `json:"thread,omitempty"`
	Comment             int64  `json:"comment,omitempty"`
	Board               int64  `json:"board,omitempty"`
	Card                int64  `json:"card,omitempty"`
	App                 int64  `json:"app,omitempty"`
	Effect              int64  `json:"effect,omitempty"`
	Record              int64  `json:"record,omitempty"`
	Reminder            string `json:"reminder,omitempty"`
	Integration         int64  `json:"integration,omitempty"`
	Publication         int64  `json:"publication,omitempty"`
	Event               int64  `json:"event,omitempty"`
	Message             int64  `json:"message,omitempty"`
	Due                 string `json:"due,omitempty"`
	Conversation        int64  `json:"conversation,omitempty"`
	ConversationRuntime int64  `json:"conversation_runtime,omitempty"`
	Child               int64  `json:"child,omitempty"`
	User                int64  `json:"user,omitempty"`
	Node                int64  `json:"node,omitempty"`
	Address             string `json:"address,omitempty"`
	FoundSignIn         int64  `json:"found_sign_in,omitempty"`
	Percent             int64  `json:"percent,omitempty"`
	Result              string `json:"result,omitempty"`
}

type Notice struct {
	UserID, WorkspaceID int64
	Kind                string
	Ref                 Ref
	DedupeKey           string
}

var errUnknownKind = errors.New("notifications: unknown kind")

func Add(ctx context.Context, tx *sql.Tx, n Notice) error {
	switch n.Kind {
	case KindConversationFinished, KindConversationBrowser, KindPermission, KindQuestion, KindLimitWaitEnded, KindAssistantRequest, KindApprovalRequested, KindCardAssigned, KindCardComment, KindCardMention, KindDocumentMention, KindAppEffectFailed, KindAppReminder, KindAppScheduleFailed, KindCardDue, KindCardOverdue, KindIntegrationEvent, KindMailboxLoginRefused, KindMailboxStalled, KindConversationShared, KindConversationHeldParts, KindConversationReminder, KindConversationNote, KindConversationMention, KindRoutineFinished, KindRoutineFailed, KindRoutineDisabled, KindBudgetReached, KindBudgetMemberReached, KindPublicationForm, KindGalleryReviewed, KindNodeWake, KindNodeNewAddress, KindSignInFound:
	default:
		return errUnknownKind
	}
	ref, err := json.Marshal(n.Ref)
	if err != nil {
		return err
	}
	at := time.Now().UTC().Format(timeFormat)
	res, err := tx.ExecContext(ctx, `
		INSERT INTO notifications (user_id, workspace_id, kind, ref, dedupe_key, created_at)
		SELECT ?, ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ?)
		ON CONFLICT (user_id, kind, dedupe_key) WHERE dedupe_key <> '' DO NOTHING`,
		n.UserID, n.WorkspaceID, n.Kind, string(ref), n.DedupeKey, at, n.WorkspaceID, n.UserID)
	if err != nil {
		return err
	}
	if made, err := res.RowsAffected(); err != nil || made == 0 {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if n.Kind != KindNodeNewAddress {
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO push_deliveries (notification_id, subscription_id, next_attempt_at, updated_at)
			SELECT ?, id, ?, ? FROM push_subscriptions WHERE user_id = ?`, id, at, at, n.UserID); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO email_deliveries (notification_id, next_attempt_at, updated_at)
		SELECT ?, ?, ? WHERE EXISTS (
			SELECT 1 FROM notification_email_prefs
			WHERE user_id = ? AND workspace_id = ? AND kind = ? AND mode = 'instant')
		AND EXISTS (
			SELECT 1 FROM notification_email_verification v JOIN users u ON u.id = v.user_id
			WHERE v.user_id = ? AND v.verified_at IS NOT NULL AND v.address = u.email)`,
		id, at, at, n.UserID, n.WorkspaceID, n.Kind, n.UserID)
	return err
}

type Options struct {
	Key        *serverkey.Key
	HTTPClient *http.Client
	Egress     *egress.Policy
	Contact    string
	Mail       *mail.Service
	PublicURL  string
	Now        func() time.Time
}

type ConversationReader interface {
	ReadableIn(ctx context.Context, q access.Querier, workspace, user, conversation, runtimeID int64) (title, owner string, ok bool, err error)
	TurnStands(ctx context.Context, q access.Querier, user int64, ref Ref) (bool, error)
	TurnStandsNow(ctx context.Context, user int64, ref Ref) (bool, error)
}

func (s *Service) SetConversations(c ConversationReader) { s.conversations = c }

const DefaultContact = "https://taskto.ai"

type Service struct {
	permissions   permissions
	db            *sql.DB
	access        *access.Checker
	key           *serverkey.Key
	vapid         *vapidKey
	client        *http.Client
	contact       atomic.Pointer[string]
	tokenCap      atomic.Pointer[func() time.Duration]
	egress        egress.Policy
	clock         func() time.Time
	mail          *mail.Service
	publicURL     string
	sched         *schedule.Service
	reminders     ReminderSource
	effects       EffectSource
	tidyEvery     time.Duration
	afterReserve  func()
	beforeSend    func()
	betweenReads  func(*sql.Tx)
	conversations ConversationReader
}

func New(ctx context.Context, sqlDB *sql.DB, spaces *access.Checker, opts Options) (*Service, error) {
	if opts.Key == nil {
		return nil, errors.New("notifications: a server key is required")
	}
	if err := config.ValidatePushContact(opts.Contact); err != nil {
		return nil, fmt.Errorf("notifications: the push contact: %w", err)
	}
	vapid, err := loadVAPID(ctx, sqlDB, opts.Key)
	if err != nil {
		return nil, err
	}
	s := &Service{db: sqlDB, access: spaces, key: opts.Key, vapid: vapid, client: opts.HTTPClient, clock: opts.Now, tidyEvery: tidyEvery, egress: egress.MustParse("public"), mail: opts.Mail, publicURL: strings.TrimRight(opts.PublicURL, "/")}
	if opts.Egress != nil {
		s.egress = *opts.Egress
	}
	if s.client == nil {
		s.client = s.egress.Client(sendTimeout)
	}
	s.SetContact(opts.Contact)
	if s.clock == nil {
		s.clock = time.Now
	}
	return s, nil
}

func (s *Service) SetContact(contact string) {
	if contact == "" {
		contact = DefaultContact
	}
	s.contact.Store(&contact)
}

func (s *Service) SetTokenCap(age func() time.Duration) { s.tokenCap.Store(&age) }

func (s *Service) tokenBorn() string {
	age := s.tokenAge()
	if age <= 0 {
		return ""
	}
	return s.stamp(s.clock().Add(-age))
}

func (s *Service) tokenAge() time.Duration {
	if f := s.tokenCap.Load(); f != nil {
		return (*f)()
	}
	return 0
}

func (s *Service) stamp(t time.Time) string { return t.UTC().Format(timeFormat) }

func (s *Service) now() string { return s.stamp(s.clock()) }

func (s *Service) write(ctx context.Context, fn func(*sql.Tx) error) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if rbErr := tx.Rollback(); !errors.Is(rbErr, sql.ErrTxDone) {
				err = errors.Join(err, rbErr)
			}
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type ReminderText struct {
	Space int64
	App   string
	Title string
}

type ReminderSource interface {
	ReminderText(ctx context.Context, c *access.Checker, userID, workspaceID int64, ref Ref) (ReminderText, bool, error)
}

func (s *Service) WithReminderSource(src ReminderSource) *Service {
	s.reminders = src
	return s
}

type EffectNotice struct {
	Record     string
	RecordType string
	RecordID   int64
	Kind       string
}

type EffectSource interface {
	EffectNotice(context.Context, *access.Checker, int64, int64, Ref) (EffectNotice, error)
}

func (s *Service) WithEffectSource(src EffectSource) *Service {
	s.effects = src
	return s
}
