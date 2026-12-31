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
	KindReceipt     Kind = "receipt_required"
	KindChanged     Kind = "changed"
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
	ReasonSecretRequired  Reason = "secret_required"
	ReasonPublicURL       Reason = "public_url"
	ReasonLastProvider    Reason = "last_provider"
	ReasonProviderSignIn  Reason = "provider_sign_in"
	ReasonNeedsComputers  Reason = "needs_computers"
	ReasonTerminalsOn     Reason = "terminals_on"
	ReasonNeedsCLIWorkers Reason = "needs_cli_workers"

	ReasonNeedsContainer   Reason = "needs_container"
	ReasonDeskTerminalsOn  Reason = "desk_terminals_on"
	ReasonBrowserOn        Reason = "browser_on"
	ReasonNotInstalled     Reason = "not_installed"
	ReasonProxyBlocked     Reason = "proxy_blocked"
	ReasonAgentUnavailable Reason = "agent_unavailable"
	ReasonThisAddress      Reason = "this_address"
)

type Error struct {
	Setting string
	Kind    Kind
	Reason  Reason
	Count   int64
	Current *string
}

func (e *Error) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("server setting %q: %s", e.Setting, e.Kind)
	}
	return fmt.Sprintf("server setting %q: %s: %s", e.Setting, e.Kind, e.Reason)
}

type Change struct {
	Name     string
	Value    *string
	Expected *string
}

func Set(name, value string) Change { return Change{Name: name, Value: &value} }

func Clear(name string) Change { return Change{Name: name} }

func (s *Service) Update(ctx context.Context, actor int64, changes []Change) error {
	_, err := s.Apply(ctx, actor, changes)
	return err
}

func (s *Service) Apply(ctx context.Context, actor int64, changes []Change) (List, error) {
	return s.ApplyReceipts(ctx, actor, changes, nil)
}

func (s *Service) ApplyReceipts(ctx context.Context, actor int64, changes []Change, receipts []Receipt) (List, error) {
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
	list, finish, err := s.applyIn(ctx, tx, actor, changes, nil, receipts)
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
	return s.applyIn(ctx, tx, actor, changes, &proof, proof.Receipts)
}

type write struct {
	d      Descriptor
	change Change
	sealed []byte
}

type plan struct {
	setup  int64
	next   map[string]row
	before state
	after  state
	writes []write
	named  []Descriptor
	cuts   []cut
}

func (s *Service) plan(ctx context.Context, tx *sql.Tx, actor int64, changes []Change, proof *Proof) (plan, error) {
	if err := s.requireOperator(ctx, tx, actor); err != nil {
		return plan{}, err
	}
	proven := proof != nil
	p := plan{}
	if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE is_setup = 1`).Scan(&p.setup); err != nil {
		return plan{}, err
	}
	rows, err := s.loadRows(ctx, tx)
	if err != nil {
		return plan{}, err
	}
	p.before = s.build(rows)
	p.next = make(map[string]row, len(rows))
	for name, r := range rows {
		p.next[name] = r
	}
	byName := map[string]Descriptor{}
	for _, d := range s.descs {
		byName[d.Name] = d
	}
	configured, err := s.providersConfigured(ctx, tx)
	if err != nil {
		return plan{}, err
	}
	seen := map[string]bool{}
	for _, c := range changes {
		d, err := s.checkChange(c, byName, seen, proven, configured)
		if err != nil {
			return plan{}, err
		}
		if current := s.shown(d, p.before); c.Expected != nil && *c.Expected != current {
			return plan{}, &Error{Setting: c.Name, Kind: KindChanged, Current: &current}
		}
		p.named = append(p.named, d)
		w := write{d: d, change: c}
		_, exists := rows[c.Name]
		switch {
		case c.Value == nil && !exists:
			continue
		case c.Value == nil:
			delete(p.next, c.Name)
		case d.Secret:
			if same, ok := s.open(c.Name, rows[c.Name]); exists && ok && same == *c.Value {
				continue
			}
			if w.sealed, err = s.key.Seal([]byte(*c.Value), sealAD(c.Name)); err != nil {
				return plan{}, err
			}
			p.next[c.Name] = row{sealed: w.sealed}
		default:
			if exists && rows[c.Name].value != nil && *rows[c.Name].value == *c.Value {
				continue
			}
			v := *c.Value
			p.next[c.Name] = row{value: &v}
		}
		p.writes = append(p.writes, w)
	}
	if err := s.checkNeeds(p.next, p.writes, proof.installs()); err != nil {
		return plan{}, err
	}
	p.after = s.build(p.next)
	if p.after.invalid != nil {
		return plan{}, &Error{Kind: KindInvalid, Reason: ReasonCombination}
	}
	if largeFileThreshold(p.after.cfg) < largeFileThreshold(p.before.cfg) {
		return plan{}, &Error{Setting: "kb_large_file_size", Kind: KindInvalid, Reason: ReasonShortensHistory}
	}
	if err := s.keepsThisHost(ctx, p); err != nil {
		return plan{}, err
	}
	if p.cuts, err = s.cuts(ctx, tx, p); err != nil {
		return plan{}, err
	}
	return p, nil
}

func (s *Service) applyIn(ctx context.Context, tx *sql.Tx, actor int64, changes []Change, proof *Proof, receipts []Receipt) (List, func(), error) {
	p, err := s.plan(ctx, tx, actor, changes, proof)
	if err != nil {
		return List{}, nil, err
	}
	widened := map[string]bool{}
	for _, w := range p.writes {
		if !w.d.Guarded {
			continue
		}
		wide, err := s.confirm(w.d, p.before.cfg, p.after.cfg, proof)
		if err != nil {
			return List{}, nil, err
		}
		widened[w.d.Name] = wide
	}
	if proof != nil {
		if err := s.checkRoute(ctx, tx, actor, p.writes, p.after.cfg, proof.SignIn); err != nil {
			return List{}, nil, err
		}
	}
	if err := s.checkReceipts(actor, p.cuts, receipts); err != nil {
		return List{}, nil, err
	}
	var staged *gallery.Triple
	if t := gallery.TripleOf(p.after.cfg); t != gallery.TripleOf(p.before.cfg) && t.URL != "" {
		if err := s.checkProbed(ctx, tx, p.after.cfg, proof); err != nil {
			return List{}, nil, err
		}
		staged = &t
	}
	if err := s.recordTransitions(ctx, tx, p.cuts); err != nil {
		return List{}, nil, err
	}
	if err := s.clearSpaceWindows(ctx, tx, actor, p.cuts); err != nil {
		return List{}, nil, err
	}
	if err := endSessionsOver(ctx, tx, p, s.now()); err != nil {
		return List{}, nil, err
	}
	if err := endAccessTokensOver(ctx, tx, p, s.now()); err != nil {
		return List{}, nil, err
	}
	at := s.now().UTC().Format("2006-01-02T15:04:05Z")
	for _, w := range p.writes {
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
			details["from"], _ = p.before.cfg.Value(w.d.Flag)
			details["to"], _ = p.after.cfg.Value(w.d.Flag)
		}
		action := audit.ServerSettingChanged
		if slices.Contains(sessionSettings, w.d.Name) {
			action = audit.SessionPolicyChanged
			delete(details, "sealed")
		}
		err = audit.Record(ctx, tx, audit.Event{
			Workspace: p.setup, Actor: actor, Action: action,
			TargetType: audit.TargetWorkspace, Target: p.setup, Details: details,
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
	saved := make(map[string]bool, len(p.writes))
	for _, w := range p.writes {
		saved[w.d.Name] = w.change.Value != nil && p.after.applied[w.d.Name]
	}
	installs, err := s.prepare(p.after)
	if err != nil {
		return List{}, nil, err
	}
	finish := func() {
		for _, install := range installs {
			install()
		}
		s.publish(p.after.cfg, saved)
	}
	return s.render(p.next, p.after), finish, nil
}

func (s *Service) checkRoute(ctx context.Context, tx *sql.Tx, actor int64, writes []write, after config.Config, signIn auth.SignIn) error {
	passwordless, err := s.passwordless(ctx, tx, actor)
	if err != nil {
		return err
	}
	for _, w := range writes {
		switch {
		case w.d.Name == "disable_password_login" && after.DisablePasswordLogin,
			w.d.Name == "public_url" && (after.DisablePasswordLogin || passwordless):
			return s.keepsRoute(ctx, tx, actor, signIn, after, w.d.Name)
		}
	}
	return nil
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

func (s *Service) checkChange(c Change, byName map[string]Descriptor, seen map[string]bool, proven, providers bool) (Descriptor, error) {
	d, ok := byName[c.Name]
	switch {
	case !ok:
		return d, &Error{Setting: c.Name, Kind: KindUnknown}
	case seen[c.Name]:
		return d, &Error{Setting: c.Name, Kind: KindInvalid, Reason: ReasonDuplicate}
	case !s.changeable(d):
		return d, &Error{Setting: c.Name, Kind: KindNotEditable}
	case s.pinnedBy(d) != "":
		return d, &Error{Setting: c.Name, Kind: KindPinned}
	case guardsNow(d, providers) && !proven:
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
	if !s.usableOnScreen(d.Name, v) && d.Name != "agent" && d.Name != "terminals" {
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
