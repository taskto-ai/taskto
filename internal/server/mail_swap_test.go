package server

import (
	"context"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/mail"
)

type heldRecorder struct {
	started chan struct{}
	release chan struct{}
	err     error
	rec     *recorder
}

func (h *heldRecorder) Send(ctx context.Context, m mail.Message) error {
	h.started <- struct{}{}
	<-h.release
	if h.err != nil {
		return h.err
	}
	return h.rec.Send(ctx, m)
}

func newHeld(err error) *heldRecorder {
	return &heldRecorder{started: make(chan struct{}, 4), release: make(chan struct{}), err: err, rec: &recorder{}}
}

func swapStack(t *testing.T, svc *mail.Service) *stack {
	t.Helper()
	return newStackWith(t, func(o *Options) { o.Mail = svc; o.MailTestCooldown = -1 })
}

func TestATestEmailNamesTheHostItWasSentThroughEvenIfTheMailerChangedMeanwhile(t *testing.T) {
	old := newHeld(&mail.SendError{Stage: mail.StageConnect, Err: context.DeadlineExceeded})
	svc := mail.NewService(old, mail.Info{Host: "old.example.com", Port: 587, Security: "starttls", From: "taskto@example.com"})
	s := swapStack(t, svc)
	type reply struct {
		code int
		body map[string]any
	}
	done := make(chan reply, 1)
	go func() {
		code, body := s.browser(s.alice.cookie, http.MethodPost, mailPath(s.one, "/test"), nil)
		done <- reply{code, body}
	}()
	<-old.started
	svc.Replace(newHeld(nil), mail.Info{Host: "new.example.com"})
	close(old.release)
	got := <-done
	params, _ := got.body["params"].(map[string]any)
	if got.code != http.StatusBadGateway || got.body["code"] != "mail_connect_failed" || params["host"] != "old.example.com" {
		t.Fatalf("%d %v", got.code, got.body)
	}
}

func TestATestEmailInFlightWhenTheMailerIsClearedIsStillAnswered(t *testing.T) {
	old := newHeld(nil)
	svc := mail.NewService(old, mail.Info{Host: "old.example.com"})
	s := swapStack(t, svc)
	done := make(chan int, 1)
	go func() {
		code, _ := s.browser(s.alice.cookie, http.MethodPost, mailPath(s.one, "/test"), nil)
		done <- code
	}()
	<-old.started
	svc.Replace(nil, mail.Info{})
	close(old.release)
	if code := <-done; code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	if len(old.rec.messages()) != 1 {
		t.Fatal("the message in flight wasn't delivered")
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, mailPath(s.one, "/test"), nil); code != http.StatusConflict || body["code"] != "mail_not_configured" {
		t.Fatalf("after the clear: %d %v", code, body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, mailPath(s.one, ""), nil); code != http.StatusOK || body["configured"] != false || body["host"] != nil {
		t.Fatalf("status after the clear: %d %v", code, body)
	}
}
