package serversettings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/gallery"
)

const (
	maxValueBytes  = 4096
	maxSecretBytes = 1024
)

var ErrNotOperator = errors.New("only the server's operator may change the server's settings")

type Kind string

const (
	KindUnknown     Kind = "unknown"
	KindNotEditable Kind = "not_editable"
	KindPinned      Kind = "pinned"
	KindInvalid     Kind = "invalid"
	KindProof       Kind = "proof_required"
	KindConfirm     Kind = "confirmation"
	KindGallery     Kind = "gallery_unverified"
)

type Reason string

const (
	ReasonDuplicate       Reason = "duplicate"
	ReasonNUL             Reason = "nul"
	ReasonControl         Reason = "control"
	ReasonTooLong         Reason = "too_long"
	ReasonSecretUnusable  Reason = "secret_unusable"
	ReasonRejected        Reason = "rejected"
	ReasonCombination     Reason = "combination"
	ReasonPhrase          Reason = "phrase"
	ReasonAddress         Reason = "address"
	ReasonChain           Reason = "chain"
	ReasonTooBig          Reason = "too_big"
	ReasonShortensHistory Reason = "would_shorten_history"
	ReasonFetch           Reason = "fetch"
	ReasonSignature       Reason = "signature"
	ReasonExpired         Reason = "expired"
	ReasonParse           Reason = "parse"
	ReasonApp             Reason = "app"
	ReasonRollback        Reason = "rollback"
	ReasonChanged         Reason = "changed"
)

type Error struct {
	Setting string
	Kind    Kind
	Reason  Reason
}

func (e *Error) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("server setting %q: %s", e.Setting, e.Kind)
	}
	return fmt.Sprintf("server setting %q: %s: %s", e.Setting, e.Kind, e.Reason)
}

type Change struct {
	Name  string
	Value *string
}

func Set(name, value string) Change { return Change{Name: name, Value: &value} }

func Clear(name string) Change { return Change{Name: name} }

func (s *Service) Update(ctx context.Context, actor int64, changes []Change) error {
	_, err := s.Apply(ctx, actor, changes)
	return err
}

func (s *Service) Apply(ctx context.Context, actor int64, changes []Change) (List, error) {
	select {
	case s.apply <- struct{}{}:
		defer func() { <-s.apply }()
	case <-ctx.Done():
		return List{}, ctx.Err()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return List{}, err
	}
	defer func() { _ = tx.Rollback() }()
	list, finish, err := s.applyIn(ctx, tx, actor, changes, nil)
	if err != nil {
		return List{}, err
	}
	if err := tx.Commit(); err != nil {
		return List{}, err
	}
	finish()
	return list, nil
}

func (s *Service) ApplyProven(ctx context.Context, tx *sql.Tx, actor int64, changes []Change, proof Proof) (List, func(), error) {
	return s.applyIn(ctx, tx, actor, changes, &proof)
}

func (s *Service) applyIn(ctx context.Context, tx *sql.Tx, actor int64, changes []Change, proof *Proof) (List, func(), error) {
	var err error
	if err := s.requireOperator(ctx, tx, actor); err != nil {
		return List{}, nil, err
	}
	var setup int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE is_setup = 1`).Scan(&setup); err != nil {
		return List{}, nil, err
	}
	rows, err := loadRows(ctx, tx)
	if err != nil {
		return List{}, nil, err
	}
	before := s.build(rows)
	next := make(map[string]row, len(rows))
	for name, r := range rows {
		next[name] = r
	}
	byName := map[string]Descriptor{}
	for _, d := range s.descs {
		byName[d.Name] = d
	}
	type write struct {
		d      Descriptor
		change Change
		sealed []byte
	}
	var writes []write
	seen := map[string]bool{}
	for _, c := range changes {
		d, err := s.checkChange(c, byName, seen, proof != nil)
		if err != nil {
			return List{}, nil, err
		}
		w := write{d: d, change: c}
		_, exists := rows[c.Name]
		switch {
		case c.Value == nil && !exists:
			continue
		case c.Value == nil:
			delete(next, c.Name)
		case d.Secret:
			if same, ok := s.open(c.Name, rows[c.Name]); exists && ok && same == *c.Value {
				continue
			}
			if w.sealed, err = s.key.Seal([]byte(*c.Value), sealAD(c.Name)); err != nil {
				return List{}, nil, err
			}
			next[c.Name] = row{sealed: w.sealed}
		default:
			if exists && rows[c.Name].value != nil && *rows[c.Name].value == *c.Value {
				continue
			}
			v := *c.Value
			next[c.Name] = row{value: &v}
		}
		writes = append(writes, w)
	}
	after := s.build(next)
	if after.invalid != nil {
		return List{}, nil, &Error{Kind: KindInvalid, Reason: ReasonCombination}
	}
	if largeFileThreshold(after.cfg) < largeFileThreshold(before.cfg) {
		return List{}, nil, &Error{Setting: "kb_large_file_size", Kind: KindInvalid, Reason: ReasonShortensHistory}
	}
	widened := map[string]bool{}
	for _, w := range writes {
		if !w.d.Guarded {
			continue
		}
		wide, err := s.confirm(w.d, before.cfg, after.cfg, proof)
		if err != nil {
			return List{}, nil, err
		}
		widened[w.d.Name] = wide
	}
	var staged *gallery.Triple
	if t := gallery.TripleOf(after.cfg); t != gallery.TripleOf(before.cfg) && t.URL != "" {
		if err := s.checkProbed(ctx, tx, after.cfg, proof); err != nil {
			return List{}, nil, err
		}
		staged = &t
	}
	at := s.now().UTC().Format("2006-01-02T15:04:05Z")
	for _, w := range writes {
		if w.change.Value == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM server_settings WHERE name = ?`, w.d.Name)
		} else if w.d.Secret {
			_, err = tx.ExecContext(ctx, `INSERT INTO server_settings (name, value, sealed, updated_by, updated_at) VALUES (?, NULL, ?, ?, ?)
				ON CONFLICT (name) DO UPDATE SET value = NULL, sealed = excluded.sealed, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
				w.d.Name, w.sealed, actor, at)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO server_settings (name, value, sealed, updated_by, updated_at) VALUES (?, ?, NULL, ?, ?)
				ON CONFLICT (name) DO UPDATE SET value = excluded.value, sealed = NULL, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
				w.d.Name, *w.change.Value, actor, at)
		}
		if err != nil {
			return List{}, nil, err
		}
		details := audit.Details{"setting": w.d.Name, "sealed": w.d.Secret}
		if w.d.Guarded {
			details["widened"] = widened[w.d.Name]
		}
		if w.d.Closed {
			details["from"], _ = before.cfg.Value(w.d.Flag)
			details["to"], _ = after.cfg.Value(w.d.Flag)
		}
		err = audit.Record(ctx, tx, audit.Event{
			Workspace: setup, Actor: actor, Action: audit.ServerSettingChanged,
			TargetType: audit.TargetWorkspace, Target: setup, Details: details,
		})
		if err != nil {
			return List{}, nil, err
		}
	}
	if staged != nil {
		if err := gallery.StagePending(ctx, tx, *staged, proof.Probed.Verified, s.now()); err != nil {
			return List{}, nil, err
		}
	}
	installs, err := s.prepare(after)
	if err != nil {
		return List{}, nil, err
	}
	finish := func() {
		for _, install := range installs {
			install()
		}
		s.publish(after.cfg)
	}
	return s.render(next, after), finish, nil
}

func (s *Service) prepare(st state) ([]func(), error) {
	s.mu.RLock()
	prepares := slices.Clone(s.prepares)
	s.mu.RUnlock()
	var installs []func()
	for _, p := range prepares {
		install, err := p(s.resolved(st))
		if err != nil {
			return nil, fmt.Errorf("serversettings: preparing the saved settings: %w", err)
		}
		if install != nil {
			installs = append(installs, install)
		}
	}
	return installs, nil
}

type needsProbe struct{ cfg config.Config }

func (*needsProbe) Error() string {
	return "the gallery's catalog has to be checked before the change is saved"
}

func (s *Service) checkProbed(ctx context.Context, tx *sql.Tx, cfg config.Config, proof *Proof) error {
	t := gallery.TripleOf(cfg)
	switch {
	case proof == nil:
		return &Error{Setting: "app_gallery_url", Kind: KindProof}
	case proof.Probed == nil:
		return &needsProbe{cfg: cfg}
	case proof.Probed.Triple != t:
		return &Error{Setting: "app_gallery_url", Kind: KindGallery, Reason: ReasonChanged}
	case !s.now().Before(proof.Probed.Verified.ExpiresAt):
		return &Error{Setting: "app_gallery_url", Kind: KindGallery, Reason: ReasonExpired}
	}
	return galleryFailure(gallery.CheckSwitchFloor(ctx, tx, t.URL, proof.Probed.Verified))
}

func galleryFailure(err error) error {
	reasons := map[string]Reason{
		gallery.CodeUnreachable: ReasonFetch, gallery.CodeSignatureInvalid: ReasonSignature, gallery.CodeExpired: ReasonExpired,
		gallery.CodeCatalogInvalid: ReasonParse, gallery.CodeAppInvalid: ReasonApp, gallery.CodeRollback: ReasonRollback,
	}
	if reason, ok := reasons[gallery.CodeOf(err)]; ok {
		return &Error{Setting: "app_gallery_url", Kind: KindGallery, Reason: reason}
	}
	return err
}

func (s *Service) probeGallery(ctx context.Context, cfg config.Config) (*Probed, error) {
	verified, err := s.probe(ctx, gallery.Options{
		URL: cfg.AppGalleryURL, Keys: cfg.AppGalleryKeys(), Client: gallery.NewClient(cfg.AppGalleryEgressPolicy()), Now: s.now,
	})
	if err != nil {
		return nil, galleryFailure(err)
	}
	return &Probed{Triple: gallery.TripleOf(cfg), Verified: verified}, nil
}

func (s *Service) requireOperator(ctx context.Context, tx *sql.Tx, actor int64) error {
	operator, err := auth.IsOperatorIn(ctx, tx, actor)
	if err != nil {
		return err
	}
	var disabled bool
	err = tx.QueryRowContext(ctx, `SELECT disabled_at IS NOT NULL FROM users WHERE id = ?`, actor).Scan(&disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotOperator
	}
	if err != nil {
		return err
	}
	if !operator || disabled {
		return ErrNotOperator
	}
	return nil
}

func (s *Service) checkChange(c Change, byName map[string]Descriptor, seen map[string]bool, proven bool) (Descriptor, error) {
	d, ok := byName[c.Name]
	switch {
	case !ok:
		return d, &Error{Setting: c.Name, Kind: KindUnknown}
	case seen[c.Name]:
		return d, &Error{Setting: c.Name, Kind: KindInvalid, Reason: ReasonDuplicate}
	case !s.editable(d):
		return d, &Error{Setting: c.Name, Kind: KindNotEditable}
	case s.pinnedBy(d) != "":
		return d, &Error{Setting: c.Name, Kind: KindPinned}
	case d.Guarded && !proven:
		return d, &Error{Setting: c.Name, Kind: KindProof}
	}
	seen[c.Name] = true
	if c.Value == nil {
		return d, nil
	}
	v := *c.Value
	if d.Secret {
		switch {
		case strings.ContainsRune(v, 0):
			return d, &Error{Setting: c.Name, Kind: KindInvalid, Reason: ReasonNUL}
		case v == "" || len(v) > maxSecretBytes || strings.ContainsAny(v, "\r\n"):
			return d, &Error{Setting: c.Name, Kind: KindInvalid, Reason: ReasonSecretUnusable}
		case len(v) > maxValueBytes:
			return d, &Error{Setting: c.Name, Kind: KindInvalid, Reason: ReasonTooLong}
		}
		return d, nil
	}
	if err := checkPlainValue(c.Name, v); err != nil {
		return d, err
	}
	probe := s.host.Clone()
	if err := probe.Set(d.Flag, v); err != nil {
		return d, &Error{Setting: c.Name, Kind: KindInvalid, Reason: ReasonRejected}
	}
	if d.Flag == "public-url" {
		if _, err := config.ValidatePublicURL(v, s.host.InsecureCookies); err != nil {
			return d, &Error{Setting: c.Name, Kind: KindInvalid, Reason: ReasonRejected}
		}
	}
	if slices.Contains(sizeSettings, d.Name) && sizeSetting(probe, d.Name) > maxScreenBytes {
		return d, &Error{Setting: c.Name, Kind: KindInvalid, Reason: ReasonTooBig}
	}
	return d, nil
}

func checkPlainValue(name, v string) error {
	switch {
	case strings.ContainsRune(v, 0):
		return &Error{Setting: name, Kind: KindInvalid, Reason: ReasonNUL}
	case len(v) > maxValueBytes:
		return &Error{Setting: name, Kind: KindInvalid, Reason: ReasonTooLong}
	case strings.ContainsFunc(v, unicode.IsControl):
		return &Error{Setting: name, Kind: KindInvalid, Reason: ReasonControl}
	}
	return nil
}
