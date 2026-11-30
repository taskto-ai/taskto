package testprovider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"taskto.ai/taskto/internal/inbound"
)

const MessagesSignatureHeader = "X-Messages-Signature"

type Message struct {
	ID          string    `json:"id"`
	Channel     string    `json:"channel"`
	Thread      string    `json:"thread"`
	From        string    `json:"from"`
	Name        string    `json:"name"`
	Subject     string    `json:"subject"`
	Body        string    `json:"body"`
	Attachments int       `json:"attachments"`
	At          time.Time `json:"at"`
}

func NewMessage(id string, at time.Time) Message {
	return Message{ID: id, Channel: inbound.ChannelEmail, Thread: "thread-" + id, From: "customer@example.test", Name: "A Customer",
		Subject: "Hello", Body: "Is anyone there?", At: at}
}

func MessagesBody(msgs ...Message) []byte {
	raw, err := json.Marshal(map[string][]Message{"messages": msgs})
	if err != nil {
		panic(err)
	}
	return raw
}

func SignMessages(secret string, body []byte) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func VerifyMessages(secret, signature string, body []byte) bool {
	got, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(body)
	return hmac.Equal(h.Sum(nil), got)
}

func ParseMessages(body []byte) ([]inbound.Message, bool) {
	var in struct {
		Messages []Message `json:"messages"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, false
	}
	out := make([]inbound.Message, 0, len(in.Messages))
	for _, m := range in.Messages {
		out = append(out, inbound.Message{ProviderID: m.ID, Channel: m.Channel, ThreadKey: m.Thread, FromAddress: m.From,
			FromName: m.Name, Subject: m.Subject, Body: m.Body, Attachments: m.Attachments, OccurredAt: m.At})
	}
	return out, true
}

type MessageSender struct {
	h      http.Handler
	path   string
	secret string
}

func NewMessageSender(h http.Handler, path, secret string) *MessageSender {
	return &MessageSender{h: h, path: path, secret: secret}
}

func (s *MessageSender) Send(msgs ...Message) *httptest.ResponseRecorder {
	body := MessagesBody(msgs...)
	return s.SendRaw(body, SignMessages(s.secret, body))
}

func (s *MessageSender) SendRaw(body []byte, signature string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, s.path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if signature != "" {
		r.Header.Set(MessagesSignatureHeader, signature)
	}
	r.RemoteAddr = "192.0.2.1:4242"
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	return rec
}
