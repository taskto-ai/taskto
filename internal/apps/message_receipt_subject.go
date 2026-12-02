package apps

import (
	"database/sql"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/inbound"
)

func receiptSubject(m inbound.Message) sql.NullString {
	if m.Channel != inbound.ChannelEmail || strings.TrimSpace(m.Subject) == "" {
		return sql.NullString{}
	}
	subject := strings.ToValidUTF8(m.Subject, "")
	if len(subject) > inbound.MaxSubject {
		subject = subject[:inbound.MaxSubject]
		for !utf8.ValidString(subject) {
			subject = subject[:len(subject)-1]
		}
	}
	return sql.NullString{String: subject, Valid: true}
}
