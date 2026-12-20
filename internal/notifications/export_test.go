package notifications

import (
	"context"
	"database/sql"

	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/schedule"
)

func (s *Service) AfterReserve(f func()) { s.afterReserve = f }

func (s *Service) BeforeSend(f func()) { s.beforeSend = f }

func (s *Service) BetweenReads(f func(*sql.Tx)) { s.betweenReads = f }

func (s *Service) SetMail(m *mail.Service) { s.mail = m }

const MaxInstantPerHour = maxInstantPerHour

func (s *Service) DigestNext(ctx context.Context, job schedule.Job) error {
	return s.digestNext(ctx, job)
}

func (s *Service) ItemOf(ctx context.Context, user, id int64) (Item, error) {
	n, err := scanStored(s.db.QueryRowContext(ctx, `SELECT `+storedColumns+` FROM notifications WHERE id = ? AND user_id = ?`, id, user))
	if err != nil {
		return Item{}, err
	}
	return s.readerFor(user).item(ctx, n)
}
