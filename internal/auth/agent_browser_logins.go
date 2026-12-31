package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"taskto.ai/taskto/internal/audit"
)

type foundLogin struct {
	publicID, browser, os, created string
	user                           int64
}

type endedLogin struct {
	user   int64
	hashes []string
}

const withWhatItMade = `(WITH RECURSIVE made(id) AS (
	VALUES (?) UNION SELECT s.public_id FROM sessions s JOIN made ON s.made_by = made.id) SELECT id FROM made)`

func (s *Service) EndAgentBrowserLogins(ctx context.Context, actor int64, hashes []string) (int, error) {
	list, err := json.Marshal(hashes)
	if err != nil {
		return 0, err
	}
	const matching = ` FROM sessions WHERE token_hash IN (SELECT value FROM json_each(?))`
	var held bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1`+matching+`)`, string(list)).Scan(&held); err != nil || !held {
		return 0, err
	}
	s.at("agent-browser-logins-found")
	var ended []endedLogin
	err = s.write(ctx, func(tx *sql.Tx) error {
		found, err := queryAll(ctx, tx, func(rows *sql.Rows, l *foundLogin) error {
			return rows.Scan(&l.publicID, &l.user, &l.browser, &l.os, &l.created)
		},
			`SELECT public_id, user_id, browser, os, created_at`+matching+` ORDER BY id DESC`, string(list))
		if err != nil {
			return err
		}
		for _, l := range found {
			hashes, err := s.endLoginAndWhatItMade(ctx, tx, actor, l)
			if err != nil {
				return err
			}
			ended = append(ended, endedLogin{user: l.user, hashes: hashes})
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, l := range ended {
		s.endLiveHashes(l.user, l.hashes...)
	}
	return len(ended), nil
}

func (s *Service) endLoginAndWhatItMade(ctx context.Context, tx *sql.Tx, actor int64, login foundLogin) ([]string, error) {
	type madeToken struct {
		id, workspace int64
		created       string
	}
	report, err := s.reportFound(ctx, tx, login)
	if err != nil {
		return nil, err
	}
	tokens, err := queryAll(ctx, tx, func(rows *sql.Rows, t *madeToken) error { return rows.Scan(&t.id, &t.workspace, &t.created) },
		`DELETE FROM access_tokens WHERE made_by IN `+withWhatItMade+` RETURNING id, workspace_id, created_at`, login.publicID)
	if err != nil {
		return nil, err
	}
	hashes, err := queryAll(ctx, tx, func(rows *sql.Rows, hash *string) error { return rows.Scan(hash) },
		`DELETE FROM sessions WHERE public_id IN `+withWhatItMade+` RETURNING token_hash`, login.publicID)
	if err != nil {
		return nil, err
	}
	for _, t := range tokens {
		if err := audit.Record(ctx, tx, audit.Event{Workspace: t.workspace, Actor: actor, Action: audit.AccessTokenRevoked,
			TargetType: audit.TargetAccessToken, Target: t.id, TargetCreated: t.created, Details: audit.Details{"cascade": true}}); err != nil {
			return nil, err
		}
	}
	if err := audit.Record(ctx, tx, audit.Event{Actor: actor, Action: audit.AgentBrowserLoginEnded,
		TargetType: audit.TargetUser, Target: login.user,
		Details: audit.Details{"desktop_logins_ended": len(hashes) - 1, "access_ended": len(tokens)}}); err != nil {
		return nil, err
	}
	return hashes, s.tellFound(ctx, tx, login.user, report, len(hashes)-1, len(tokens))
}

func queryAll[T any](ctx context.Context, tx *sql.Tx, scan func(*sql.Rows, *T) error, query string, args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []T
	for rows.Next() {
		var one T
		if err := scan(rows, &one); err != nil {
			return nil, err
		}
		all = append(all, one)
	}
	return all, errors.Join(rows.Err(), rows.Close())
}
