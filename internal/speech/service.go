package speech

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	speakTimeout = 60 * time.Second
	maxInFlight  = 4
)

type Replies interface {
	ReplyText(ctx context.Context, workspace, user, conversation, entry int64, index int) (string, error)
}

type Permissions interface {
	PermissionText(ctx context.Context, workspace, user, conversation int64, id string) (string, string, error)
}

type Config struct {
	DB               *sql.DB
	Key              *serverkey.Key
	Egress           egress.Policy
	Replies          Replies
	Local            Engine
	ClientTimeout    time.Duration
	SynthesisTimeout time.Duration
}

type Service struct {
	db         *sql.DB
	key        *serverkey.Key
	egress     egress.Policy
	client     *http.Client
	replies    Replies
	local      Engine
	busy       chan struct{}
	deadline   time.Duration
	beforeCall func()
	settingsMu sync.RWMutex
	users      sync.Map
	resolve    egress.Resolver
	language   func(r *http.Request, browser string) string

	afterSettingsRead func()
}

func New(o Config) *Service {
	if o.ClientTimeout <= 0 {
		o.ClientTimeout = speakTimeout
	}
	if o.SynthesisTimeout <= 0 {
		o.SynthesisTimeout = speakTimeout
	}
	return &Service{
		db: o.DB, key: o.Key, egress: o.Egress, replies: o.Replies, local: o.Local,
		client: o.Egress.Client(o.ClientTimeout), busy: make(chan struct{}, maxInFlight), deadline: o.SynthesisTimeout,
	}
}

func (s *Service) engine(workspaceID int64, st settings) (string, Engine, error) {
	switch st.engine {
	case EngineAPI:
		key, err := s.apiKey(workspaceID, st)
		if err != nil {
			return "", nil, err
		}
		return EngineAPI, apiEngine{client: s.client, baseURL: st.baseURL, model: st.model, voice: st.voice, key: key}, nil
	case EngineLocal:
		if s.local == nil {
			return "", nil, &Unavailable{
				Reason: "the server's local voice is off (speech_local): a workspace admin can choose another engine in Settings",
				Code:   apierr.CodeSpeechLocalOff,
			}
		}
		return EngineLocal, s.local, nil
	}
	return "", nil, &Unavailable{Reason: "spoken replies are off in this workspace", Code: apierr.CodeSpeechOff}
}

func (s *Service) checkEgress(ctx context.Context, baseURL string) error {
	u, err := url.Parse(baseURL)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.egress.Check(ctx, strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), s.resolve)
}

func (s *Service) claim(userID int64) bool {
	_, busy := s.users.LoadOrStore(userID, struct{}{})
	return !busy
}

func (s *Service) release(userID int64) { s.users.Delete(userID) }
