package recordstore

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxRevisions = 500
	maxToken     = 512
)

var actionPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

type Attribution struct {
	Via         Via    `json:"via,omitempty"`
	Token       string `json:"token,omitempty"`
	Action      string `json:"action,omitempty"`
	System      string `json:"system,omitempty"`
	Effect      int64  `json:"effect,omitempty"`
	Publication int64  `json:"publication,omitempty"`
}

type System struct {
	Integration int64
	Effect      int64
	Publication int64
	Action      string
}

type who struct {
	user                sql.NullInt64
	via                 Via
	token, action       sql.NullString
	system              sql.NullString
	effect, publication sql.NullInt64
	at                  string
}

func nullText(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func nullID(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: n != 0} }

func (a Actor) check() error {
	if !slices.Contains([]Via{ViaApp, ViaAgent, ViaCLI, ViaRoutine, ViaAPI}, a.Via) {
		return refuse("", BadVia)
	}
	if !shownText(a.Token) || len(a.Token) > maxToken || (a.Action != "" && !actionPattern.MatchString(a.Action)) {
		return refuse("", BadActor)
	}
	return nil
}

func shownText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' ||
			(r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
	})
}

func (a Actor) who() who {
	return who{user: nullID(a.ID), via: a.Via, token: nullText(a.Token), action: nullText(a.Action)}
}

func (s System) check(creates bool) error {
	set := 0
	for _, n := range []int64{s.Integration, s.Effect, s.Publication} {
		if n < 0 {
			return refuse("", BadActor)
		}
		if n > 0 {
			set++
		}
	}
	if set != 1 || !actionPattern.MatchString(s.Action) || (creates && s.Effect != 0) || (!creates && s.Publication != 0) {
		return refuse("", BadActor)
	}
	return nil
}

func (s System) who() who {
	w := who{via: ViaApp, action: nullText(s.Action), effect: nullID(s.Effect), publication: nullID(s.Publication)}
	if s.Integration != 0 {
		w.system = nullText("integration:" + strconv.FormatInt(s.Integration, 10))
	}
	return w
}

const attributionColumns = `, r.updated_by,
	r.created_via, r.created_token, r.created_action, r.created_system, r.created_publication,
	r.updated_via, r.updated_token, r.updated_action, r.updated_system, r.updated_effect,
	r.deleted_via, r.deleted_token, r.deleted_action`

type scannedAttribution struct {
	updatedBy                                              sql.NullInt64
	createdVia, createdToken, createdAction, createdSystem sql.NullString
	createdPublication                                     sql.NullInt64
	updatedVia, updatedToken, updatedAction, updatedSystem sql.NullString
	updatedEffect                                          sql.NullInt64
	deletedVia, deletedToken, deletedAction                sql.NullString
}

func (a *scannedAttribution) targets() []any {
	return []any{&a.updatedBy,
		&a.createdVia, &a.createdToken, &a.createdAction, &a.createdSystem, &a.createdPublication,
		&a.updatedVia, &a.updatedToken, &a.updatedAction, &a.updatedSystem, &a.updatedEffect,
		&a.deletedVia, &a.deletedToken, &a.deletedAction}
}

func (a *scannedAttribution) fill(r *Record) {
	if a.updatedBy.Valid {
		r.UpdatedBy = &a.updatedBy.Int64
	}
	r.Created = Attribution{Via: Via(a.createdVia.String), Token: a.createdToken.String, Action: a.createdAction.String,
		System: a.createdSystem.String, Publication: a.createdPublication.Int64}
	r.Updated = Attribution{Via: Via(a.updatedVia.String), Token: a.updatedToken.String, Action: a.updatedAction.String,
		System: a.updatedSystem.String, Effect: a.updatedEffect.Int64}
	if r.DeletedAt != nil {
		r.Deleted = &Attribution{Via: Via(a.deletedVia.String), Token: a.deletedToken.String, Action: a.deletedAction.String}
	}
}

func recordHistory(ctx context.Context, tx *sql.Tx, collection int64, r Record, op, raw string, by who) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO record_history
		(record_id, collection_id, op, data, version, created_by, actor, via, token, action, system, effect, publication, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, coalesce(?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now')))`,
		r.ID, collection, op, raw, r.Version, r.creator(), by.user, by.via, by.token, by.action, by.system, by.effect, by.publication,
		nullText(by.at)); err != nil {
		return err
	}
	if r.Version <= MaxRevisions {
		return nil
	}
	return trimHistory(ctx, tx, collection, r.ID, r.Version)
}

func trimHistory(ctx context.Context, tx *sql.Tx, collection, id, version int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM record_history WHERE record_id = ? AND collection_id = ? AND version <= ?
		AND NOT EXISTS (SELECT 1 FROM record_collections c WHERE c.id = record_history.collection_id AND `+SpaceHeldCollection+`)`,
		id, collection, version-MaxRevisions)
	return err
}

func (by who) updated(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE records SET updated_by = ?, updated_via = ?, updated_token = ?, updated_action = ?,
		updated_system = ?, updated_effect = ? WHERE id = ?`,
		by.user, by.via, by.token, by.action, by.system, by.effect, id)
	return err
}
