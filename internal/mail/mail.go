package mail

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
)

type Message struct {
	To      []string
	Subject string
	Text    string
	HTML    string

	MessageID  string
	InReplyTo  string
	References []string
}

type Sender interface {
	Send(ctx context.Context, m Message) error
}

var ErrNotConfigured = errors.New("mail: outgoing email isn't configured")

type Stage string

const (
	StageConnect  Stage = "connect"
	StageTLS      Stage = "tls"
	StageAuth     Stage = "auth"
	StageRejected Stage = "rejected"
	StageSend     Stage = "send"
)

type SendError struct {
	Stage     Stage
	Code      int
	Err       error
	Ambiguous bool
	AfterData bool
}

func (e *SendError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("mail: %s: %d: %v", e.Stage, e.Code, e.Err)
	}
	return fmt.Sprintf("mail: %s: %v", e.Stage, e.Err)
}

func (e *SendError) Unwrap() error { return e.Err }

type Info struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
	From     string `json:"from"`
	SignsIn  bool   `json:"-"`
}

type current struct {
	sender Sender
	info   Info
}

type Service struct {
	cur     atomic.Pointer[current]
	catalog *Catalog
	brand   func(context.Context) (string, error)
}

type Handle struct {
	cur     *current
	catalog *Catalog
	brand   func(context.Context) (string, error)
}

func NewService(sender Sender, info Info) *Service {
	s := &Service{catalog: DefaultCatalog()}
	s.Replace(sender, info)
	return s
}

func (s *Service) WithBrand(brand func(context.Context) (string, error)) *Service {
	s.brand = brand
	return s
}

func (s *Service) Replace(sender Sender, info Info) {
	if sender == nil {
		s.cur.Store(nil)
		return
	}
	s.cur.Store(&current{sender: sender, info: info})
}

func (s *Service) Acquire() (*Handle, bool) {
	if s == nil {
		return nil, false
	}
	c := s.cur.Load()
	if c == nil {
		return nil, false
	}
	return &Handle{cur: c, catalog: s.Catalog(), brand: s.brand}, true
}

func (s *Service) Configured() bool {
	_, ok := s.Acquire()
	return ok
}

func (s *Service) Info() Info {
	h, ok := s.Acquire()
	if !ok {
		return Info{}
	}
	return h.Info()
}

func (h *Handle) Info() Info { return h.cur.info }

func (h *Handle) Send(ctx context.Context, m Message) error { return h.cur.sender.Send(ctx, m) }

func (h *Handle) SendTemplate(ctx context.Context, to, locale, name string, params map[string]string) error {
	brand := Product
	if h.brand != nil {
		if custom, err := h.brand(ctx); err == nil {
			brand = custom
		}
	}
	c, err := h.catalog.RenderAs(brand, locale, name, params)
	if err != nil {
		return err
	}
	return h.cur.sender.Send(ctx, Message{To: []string{to}, Subject: c.Subject, Text: c.Text, HTML: c.HTML})
}

func (s *Service) Catalog() *Catalog {
	if s == nil || s.catalog == nil {
		return DefaultCatalog()
	}
	return s.catalog
}

func (s *Service) Send(ctx context.Context, m Message) error {
	h, ok := s.Acquire()
	if !ok {
		return ErrNotConfigured
	}
	return h.Send(ctx, m)
}

func (s *Service) SendTemplate(ctx context.Context, to, locale, name string, params map[string]string) error {
	h, ok := s.Acquire()
	if !ok {
		return ErrNotConfigured
	}
	return h.SendTemplate(ctx, to, locale, name, params)
}
