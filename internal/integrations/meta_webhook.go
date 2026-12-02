package integrations

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/inbound"
)

var metaDigits = regexp.MustCompile(`^[0-9]+$`)
var metaUserID = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)

func (meta) VerifySubscription(q url.Values, token Secret) (string, bool) {
	mode, mt := q["hub.mode"]
	supplied, st := q["hub.verify_token"]
	challenges, ct := q["hub.challenge"]
	var got, expected [32]byte
	if len(supplied) == 1 {
		copy(got[:], supplied[0])
	}
	copy(expected[:], token.Reveal())
	matches := subtle.ConstantTimeCompare(got[:], expected[:]) == 1
	if !mt || !st || !ct || len(mode) != 1 || len(supplied) != 1 || len(challenges) != 1 {
		return "", false
	}
	c := challenges[0]
	return c, mode[0] == "subscribe" && len(token.Reveal()) == 32 && len(supplied[0]) == 32 && matches && len(c) > 0 && len(c) <= 64 && metaDigits.MatchString(c)
}

func (meta) VerifyWebhook(h http.Header, body []byte, secrets WebhookSecrets, _ time.Time) error {
	values := h.Values("X-Hub-Signature-256")
	if len(values) != 1 || len(values[0]) != 71 || !strings.HasPrefix(values[0], "sha256=") {
		return errMalformedHeader
	}
	sig, err := hex.DecodeString(values[0][7:])
	if err != nil {
		return errMalformedHeader
	}
	matched := 0
	for _, secret := range []Secret{secrets.Current, secrets.Previous} {
		key := verifyPad
		real := 0
		if secret != "" {
			key = []byte(secret.Reveal())
			real = 1
		}
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write(body)
		matched |= subtle.ConstantTimeCompare(mac.Sum(nil), sig) & real
	}
	if matched != 1 {
		return errBadSignature
	}
	return nil
}

type metaReceiver struct {
	meta
	settings map[string]string
	now      time.Time
}

func (meta) WithSettings(settings map[string]string, now time.Time) MessageReceiver {
	return metaReceiver{settings: settings, now: now}
}
func (meta) NormalizeMessages([]byte) ([]inbound.Message, bool) { return nil, false }
func (m metaReceiver) NormalizeMessages(body []byte) ([]inbound.Message, bool) {
	var envelope struct {
		Object string `json:"object"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return nil, false
	}
	if envelope.Object == "instagram" {
		return m.normalizeInstagram(body)
	}
	var data struct {
		Object string `json:"object"`
		Entry  []struct {
			Changes []struct {
				Field string `json:"field"`
				Value struct {
					Metadata struct {
						Phone string `json:"phone_number_id"`
					} `json:"metadata"`
					Contacts []struct {
						ID      string `json:"wa_id"`
						UserID  string `json:"user_id"`
						Profile struct {
							Name string `json:"name"`
						} `json:"profile"`
					} `json:"contacts"`
					Messages []struct {
						ID         string `json:"id"`
						From       string `json:"from"`
						FromUserID string `json:"from_user_id"`
						Timestamp  string `json:"timestamp"`
						Type       string `json:"type"`
						Text       struct {
							Body string `json:"body"`
						} `json:"text"`
						Button struct {
							Text string `json:"text"`
						} `json:"button"`
						Interactive struct {
							Button struct {
								Title string `json:"title"`
							} `json:"button_reply"`
							List struct {
								Title string `json:"title"`
							} `json:"list_reply"`
						} `json:"interactive"`
					} `json:"messages"`
				} `json:"value"`
			} `json:"changes"`
		} `json:"entry"`
	}
	if json.Unmarshal(body, &data) != nil || data.Object != "whatsapp_business_account" {
		return nil, false
	}
	var out []inbound.Message
	for _, entry := range data.Entry {
		for _, change := range entry.Changes {
			v := change.Value
			if change.Field != "messages" || v.Metadata.Phone != m.settings["whatsapp_phone_number_id"] {
				continue
			}
			for _, msg := range v.Messages {
				ts, err := strconv.ParseInt(msg.Timestamp, 10, 64)
				if err != nil {
					continue
				}
				at := time.Unix(ts, 0)
				if at.Before(m.now.Add(-7*24*time.Hour)) || at.After(m.now.Add(5*time.Minute)) {
					continue
				}
				address, thread := "+"+msg.From, "wa:"+msg.From
				switch {
				case metaDigits.MatchString(msg.From):
				case msg.From == "" && metaUserID.MatchString(msg.FromUserID):
					address, thread = "bsuid:"+msg.FromUserID, "wa:bsuid:"+msg.FromUserID
				default:
					continue
				}
				item := inbound.Message{ProviderID: msg.ID, Channel: inbound.ChannelWhatsApp, ThreadKey: thread, FromAddress: address, OccurredAt: at}
				for _, c := range v.Contacts {
					if (msg.From != "" && c.ID == msg.From) || (msg.From == "" && c.UserID == msg.FromUserID) {
						item.FromName = c.Profile.Name
						break
					}
				}
				switch msg.Type {
				case "text":
					item.Body = msg.Text.Body
				case "button":
					item.Body = msg.Button.Text
				case "interactive":
					item.Body = msg.Interactive.Button.Title
					if item.Body == "" {
						item.Body = msg.Interactive.List.Title
					}
				case "image", "audio", "video", "document", "sticker":
					item.Attachments = 1
				default:
					continue
				}
				out = append(out, item)
			}
		}
	}
	return out, true
}

// normalizeInstagram accepts only messages addressed to the configured account.
func (m metaReceiver) normalizeInstagram(body []byte) ([]inbound.Message, bool) {
	var data struct {
		Entry []struct {
			ID        string `json:"id"`
			Messaging []struct {
				Sender struct {
					ID string `json:"id"`
				} `json:"sender"`
				Timestamp int64 `json:"timestamp"`
				Message   *struct {
					ID          string            `json:"mid"`
					Text        string            `json:"text"`
					Echo        bool              `json:"is_echo"`
					Deleted     bool              `json:"is_deleted"`
					Attachments []json.RawMessage `json:"attachments"`
				} `json:"message"`
			} `json:"messaging"`
		} `json:"entry"`
	}
	if json.Unmarshal(body, &data) != nil {
		return nil, false
	}
	var out []inbound.Message
	account := m.settings["instagram_account_id"]
	for _, entry := range data.Entry {
		if account == "" || entry.ID != account {
			continue
		}
		for _, event := range entry.Messaging {
			msg := event.Message
			if msg == nil || msg.Echo || msg.Deleted || !metaDigits.MatchString(event.Sender.ID) {
				continue
			}
			at := time.UnixMilli(event.Timestamp)
			if at.Before(m.now.Add(-7*24*time.Hour)) || at.After(m.now.Add(5*time.Minute)) {
				continue
			}
			address := "ig:" + event.Sender.ID
			out = append(out, inbound.Message{ProviderID: msg.ID, Channel: inbound.ChannelInstagram, ThreadKey: address, FromAddress: address, OccurredAt: at, Body: msg.Text, Attachments: len(msg.Attachments)})
		}
	}
	return out, true
}
