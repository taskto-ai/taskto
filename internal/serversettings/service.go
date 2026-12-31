package serversettings

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/gallery"
	"taskto.ai/taskto/internal/localmodel"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	SourceDefault = "default"
	SourceHost    = "host"
	SourceScreen  = "screen"

	StateSet    = "set"
	StateNotSet = "not set"
)

type Setting struct {
	Name            string  `json:"name"`
	Flag            string  `json:"flag,omitempty"`
	Env             string  `json:"env,omitempty"`
	Group           Group   `json:"group"`
	Value           string  `json:"value"`
	Default         *string `json:"default,omitempty"`
	Source          string  `json:"source"`
	HostSource      string  `json:"host_source,omitempty"`
	Secret          bool    `json:"secret"`
	Editable        bool    `json:"editable"`
	RestartRequired bool    `json:"restart_required"`
	PendingRestart  bool    `json:"pending_restart"`
	SavedIgnored    bool    `json:"saved_ignored"`
	Guarded         bool    `json:"guarded"`

	Install Install `json:"install,omitempty"`

	Models []localmodel.Info `json:"models,omitempty"`

	OtherHosts []string `json:"other_hosts,omitempty"`
}

type List struct {
	Settings []Setting      `json:"settings" apitypes:"nonnull"`
	Restart  *RestartStatus `json:"restart,omitempty"`
}

type Options struct {
	Descriptors []Descriptor
	Now         func() time.Time
	Probe       func(ctx context.Context, opts gallery.Options) (gallery.Verified, error)
	Installs    Installs
}

type Service struct {
	db    *sql.DB
	key   *serverkey.Key
	host  config.Config
	descs []Descriptor
	now   func() time.Time
	probe func(ctx context.Context, opts gallery.Options) (gallery.Verified, error)

	installs Installs
	accounts *auth.Service
	apply    chan struct{}
	subs     []func(config.Config, map[string]bool)

	sso *auth.SSOStore

	instance     string
	restart      Restarter
	restarting   bool
	runningTurns func() int

	mu             sync.RWMutex
	usage          Usage
	running        config.Config
	runningSecrets map[string][]byte
	selectors      map[string]localmodel.Selector
	runningSSO     map[string]string
	runningSSOURL  string
	prepares       []Prepare
	beforeCount    func()
}

func New(db *sql.DB, key *serverkey.Key, host config.Config, opts Options) (*Service, error) {
	if opts.Descriptors == nil {
		opts.Descriptors = Registry()
	}
	opts.Descriptors = slices.Clone(opts.Descriptors)
	if err := checkDescriptors(opts.Descriptors); err != nil {
		return nil, err
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Probe == nil {
		opts.Probe = gallery.Probe
	}
	host = host.Clone()
	return &Service{instance: rand.Text(), apply: make(chan struct{}, 1), db: db, key: key, host: host, descs: opts.Descriptors, now: opts.Now, probe: opts.Probe, installs: opts.Installs,
		running: host.Clone(), runningSecrets: map[string][]byte{}, sso: auth.NewSSOStore(db, key)}, nil
}

func (s *Service) Subscribe(f func(config.Config)) {
	s.subscribe(func(cfg config.Config, _ map[string]bool) { f(cfg) })
}

func (s *Service) subscribe(f func(config.Config, map[string]bool)) {
	s.apply <- struct{}{}
	defer func() { <-s.apply }()
	s.subs = append(s.subs, f)
}

func (s *Service) publish(cfg config.Config, saved map[string]bool) {
	for _, f := range s.subs {
		f(cfg.Clone(), saved)
	}
}

type row struct {
	value  *string
	sealed []byte
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

const ssoRowsKey = "\x00sso_rows"

func (s *Service) loadRows(ctx context.Context, q querier) (map[string]row, error) {
	rows, err := readRows(ctx, q)
	if err != nil {
		return nil, err
	}
	if s.rowProvidersPinned(s.host) {
		return rows, nil
	}
	list, err := s.sso.List(ctx, q)
	if err != nil {
		return nil, err
	}
	if len(auth.Usable(list)) > 0 {
		rows[ssoRowsKey] = row{}
	}
	return rows, nil
}

func (s *Service) rowProvidersActive(rows map[string]row, cfg config.Config) bool {
	_, ok := rows[ssoRowsKey]
	return ok && cfg.PublicURL != ""
}

func (s *Service) rowProvidersPinned(cfg config.Config) bool {
	return cfg.SSOProviders != "" || cfg.PinnedBy("sso-providers") != ""
}

func readRows(ctx context.Context, q querier) (map[string]row, error) {
	rs, err := q.QueryContext(ctx, `SELECT name, value, sealed FROM server_settings`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rs.Close() }()
	rows := map[string]row{}
	for rs.Next() {
		var name string
		var r row
		if err := rs.Scan(&name, &r.value, &r.sealed); err != nil {
			return nil, err
		}
		rows[name] = r
	}
	return rows, rs.Err()
}

func sealAD(name string) []byte { return []byte("taskto server_setting v1\x00" + name) }

func (s *Service) editable(d Descriptor) bool { return d.Editable && !d.Bootstrap }

func (s *Service) pinFlag(d Descriptor) string {
	if d.PinnedWith != "" {
		return d.PinnedWith
	}
	return d.Flag
}

func (s *Service) pinnedBy(d Descriptor) string {
	if by := s.host.PinnedBy(s.pinFlag(d)); by != "" {
		return by
	}
	if d.Name == "disable_password_login" {
		return s.pinnedProviders()
	}
	return ""
}

func (s *Service) pinnedVia(d Descriptor, pin string) (string, string) {
	if pin == "" || d.Name != "disable_password_login" || s.host.PinnedBy(d.Flag) != "" {
		return d.Flag, d.Env
	}
	for _, p := range s.descs {
		if p.Name == "sso_providers" {
			return p.Flag, p.Env
		}
	}
	return d.Flag, d.Env
}

func (s *Service) live(d Descriptor) bool { return s.editable(d) && s.pinnedBy(d) == "" }

func (s *Service) open(name string, r row) (string, bool) {
	if r.sealed == nil {
		return "", false
	}
	plain, err := s.key.Open(r.sealed, sealAD(name))
	if err != nil {
		return "", false
	}
	return string(plain), true
}

const smtpPassword = "smtp_password"

type state struct {
	cfg     config.Config
	applied map[string]bool
	ignored map[string]bool
	secrets map[string]Secret
	invalid error
}

func (s *Service) build(rows map[string]row) state {
	st := state{cfg: s.host.Clone(), applied: map[string]bool{}, ignored: map[string]bool{}, secrets: map[string]Secret{}}
	for _, d := range s.descs {
		r, ok := rows[d.Name]
		if !ok || !s.live(d) {
			continue
		}
		if d.Secret {
			plain, opened := s.open(d.Name, r)
			if !opened {
				st.ignored[d.Name] = true
				continue
			}
			st.secrets[d.Name] = Secret(plain)
		} else if r.value == nil || !s.usableOnScreen(d.Name, *r.value) || st.cfg.Set(d.Flag, *r.value) != nil {
			st.ignored[d.Name] = true
			continue
		}
		st.applied[d.Name] = true
	}
	st.cfg.SSORows = s.rowProvidersActive(rows, st.cfg)
	st.cfg.SMTPPasswordSaved = st.applied[smtpPassword]
	if err := config.Validate(&st.cfg); err != nil {
		st.invalid = err
		return s.keepGuarded(st, rows)
	}
	return st
}

func (s *Service) keepGuarded(failed state, rows map[string]row) state {
	st := state{cfg: s.host.Clone(), applied: map[string]bool{}, ignored: failed.ignored, secrets: map[string]Secret{}, invalid: failed.invalid}
	var together []Descriptor
	st.cfg.SSORows = s.rowProvidersActive(rows, st.cfg)
	for _, d := range s.descs {
		if !failed.applied[d.Name] {
			continue
		}
		if (!d.Guarded && !d.Standalone) || d.Secret {
			st.ignored[d.Name] = true
			continue
		}
		next := st.cfg.Clone()
		if next.Set(d.Flag, *rows[d.Name].value) == nil && config.Validate(&next) == nil {
			st.cfg = next
			st.applied[d.Name] = true
			continue
		}
		together = append(together, d)
	}
	joint := st.cfg.Clone()
	var names []string
	for _, d := range together {
		if joint.Set(d.Flag, *rows[d.Name].value) == nil {
			names = append(names, d.Name)
		} else {
			st.ignored[d.Name] = true
		}
	}
	if config.Validate(&joint) != nil {
		for _, name := range names {
			st.ignored[name] = true
		}
		return st
	}
	st.cfg = joint
	for _, name := range names {
		st.applied[name] = true
	}
	return st
}

func (s *Service) Resolve(ctx context.Context) (Resolved, error) {
	rows, err := s.loadRows(ctx, s.db)
	if err != nil {
		return Resolved{}, err
	}
	return s.resolved(s.build(rows)), nil
}

func (s *Service) resolved(st state) Resolved {
	return Resolved{Config: st.cfg.Clone(), Secrets: maps.Clone(st.secrets)}
}

func (s *Service) OnApply(p Prepare) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prepares = append(s.prepares, p)
}

func (s *Service) appliedSecrets(rows map[string]row, st state) map[string][]byte {
	out := map[string][]byte{}
	for _, d := range s.descs {
		if d.Secret && st.applied[d.Name] {
			out[d.Name] = rows[d.Name].sealed
		}
	}
	return out
}

func (s *Service) Overlay(ctx context.Context) (config.Config, error) {
	rows, err := s.loadRows(ctx, s.db)
	if err != nil {
		return config.Config{}, err
	}
	st := s.build(rows)
	for name := range st.ignored {
		slog.WarnContext(ctx, "server settings: a saved value is ignored", "setting", name)
	}
	if st.invalid != nil {
		slog.WarnContext(ctx, "server settings: the saved values together don't pass the checks of a start, so only the saved network restrictions and retentions that pass on their own are used")
	}
	s.mu.Lock()
	s.running, s.runningSecrets = st.cfg.Clone(), s.appliedSecrets(rows, st)
	s.mu.Unlock()
	return st.cfg, nil
}

func (s *Service) Settings(ctx context.Context) (List, error) {
	rows, err := s.loadRows(ctx, s.db)
	if err != nil {
		return List{}, err
	}
	return s.render(rows, s.build(rows)), nil
}

func (s *Service) render(rows map[string]row, st state) List {
	applied := s.appliedSecrets(rows, st)
	s.mu.RLock()
	running, runningSecrets, selectors := s.running, s.runningSecrets, s.selectors
	s.mu.RUnlock()

	defaults := s.host.Defaults()
	out := List{Settings: make([]Setting, 0, len(s.descs))}
	for _, d := range s.descs {
		pin := s.pinnedBy(d)
		flag, env := s.pinnedVia(d, pin)
		item := Setting{
			Name: d.Name, Flag: flag, Env: env, Group: d.Group, Secret: d.Secret,
			Editable: s.live(d) && s.changeable(d), RestartRequired: d.RestartRequired, SavedIgnored: st.ignored[d.Name],
			Guarded: d.Guarded, Source: SourceDefault, HostSource: pin,
		}
		switch {
		case pin != "":
			item.Source = SourceHost
		case st.applied[d.Name]:
			item.Source = SourceScreen
		}
		item.Value = s.shown(d, st)
		if d.Secret {
			item.PendingRestart = d.RestartRequired && !bytes.Equal(applied[d.Name], runningSecrets[d.Name])
		} else {
			item.Default = defaultOf(d, defaults)
			item.PendingRestart = d.RestartRequired && effective(d, running) != item.Value
		}
		if sel, ok := selectors[d.Name]; ok {
			item.Models = sel.LocalModels()
		}
		out.Settings = append(out.Settings, item)
	}
	return out
}

func defaultOf(d Descriptor, defaults config.Config) *string {
	if d.Name == "cli_workers" && defaults.CLIWorkers == "" {
		return nil
	}
	if d.Name == "data_dir" {
		defaults.DataDir = config.Default().DataDir
	}
	value := effective(d, defaults)
	return &value
}

func (s *Service) shown(d Descriptor, st state) string {
	switch {
	case !d.Secret:
		return effective(d, st.cfg)
	case s.pinnedBy(d) != "" || st.applied[d.Name]:
		return StateSet
	}
	return StateNotSet
}

func (s *Service) Secret(ctx context.Context, name string) (string, bool, error) {
	for _, d := range s.descs {
		if d.Name != name || !d.Secret || !s.live(d) {
			continue
		}
		if !d.RestartRequired {
			resolved, err := s.Resolve(ctx)
			if err != nil {
				return "", false, err
			}
			plain, ok := resolved.Secrets[name]
			return plain.Reveal(), ok, nil
		}
		s.mu.RLock()
		blob := s.runningSecrets[name]
		s.mu.RUnlock()
		if blob == nil {
			return "", false, nil
		}
		plain, ok := s.open(name, row{sealed: blob})
		return plain, ok, nil
	}
	return "", false, nil
}
