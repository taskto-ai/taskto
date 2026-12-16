package publish

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

type Domain struct {
	Host     string `json:"host"`
	Target   string `json:"target"`
	Value    string `json:"value"`
	Verified bool   `json:"verified"`
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var errDomain = apierr.New(http.StatusBadRequest, apierr.CodePublicationDomain, "invalid or unverified publication domain")

func (s *Service) domain(host string, id int64) (Domain, error) {
	u, err := url.Parse(s.publicURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return Domain{}, errNoPublicURL
	}
	target := strings.ToLower(u.Hostname())
	host = strings.ToLower(strings.TrimSpace(host))
	if len(host) > 245 || host == target || strings.HasSuffix(target, "."+host) || net.ParseIP(host) != nil {
		return Domain{}, errDomain
	}
	suffix, icann := publicsuffix.PublicSuffix(host)
	if !icann || suffix == host {
		return Domain{}, errDomain
	}
	for label := range strings.SplitSeq(host, ".") {
		if !domainLabel.MatchString(label) {
			return Domain{}, errDomain
		}
	}
	mac := s.key.MAC("publication DNS proof", fmt.Appendf(nil, "%d|%s|%s", id, target, host))
	return Domain{Host: host, Target: target, Value: "taskto=" + base64.RawURLEncoding.EncodeToString(mac)}, nil
}

func (s *Service) WithLookupTXT(lookup func(context.Context, string) ([]string, error)) *Service {
	s.lookupTXT = lookup
	return s
}

func (s *Service) proof(ctx context.Context, d Domain) bool {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	values, err := s.lookupTXT(ctx, "_taskto."+d.Host+".")
	return err == nil && slices.Contains(values, d.Value)
}

func (s *Service) domainOwner(ctx context.Context, tx *sql.Tx, sp access.Space, actor, id int64) (int64, error) {
	if err := s.mayWrite(ctx, tx, actor, sp); err != nil {
		return 0, err
	}
	var revision int64
	p, err := live(ctx, tx, id, sp, ", revision", &revision)
	if err != nil {
		return 0, err
	}
	if p.Ended || p.Kind != KindDocument || p.Access != "public" {
		return 0, ErrNotFound
	}
	return revision, s.mustPublisher(ctx, tx, actor, sp, id)
}

func (s *Service) handleDomain(w http.ResponseWriter, r *http.Request) {
	ctx, sp, actor, id := r.Context(), spaceOf(r), caller(r), publicationID(r)
	var d Domain
	var revision int64
	err := s.spaces.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		var err error
		revision, err = s.domainOwner(ctx, tx, sp, actor, id)
		if err != nil {
			return err
		}
		var saved string
		var until int64
		err = tx.QueryRowContext(ctx, "SELECT host,verified_until FROM publication_domains WHERE publication_id=?", id).Scan(&saved, &until)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		host := r.URL.Query().Get("host")
		if host == "" {
			host = saved
		}
		if host == "" || r.Method == http.MethodDelete {
			return nil
		}
		d, err = s.domain(host, id)
		d.Verified = d.Host == saved && until > s.now().Unix()
		return err
	})
	if err != nil || r.Method == http.MethodGet {
		reply(w, r, http.StatusOK, d, err)
		return
	}
	connect := r.Method == http.MethodPost
	if connect {
		if ok, wait := s.domains.Take(fmt.Sprint(actor)); !ok {
			tooManyReads(w, wait)
			return
		}
		if d.Host == "" || !s.proof(ctx, d) {
			reply(w, r, 0, nil, errDomain)
			return
		}
	}
	err = s.writeSpace(ctx, actor, sp, connect, func(tx *sql.Tx) error {
		current, err := s.domainOwner(ctx, tx, sp, actor, id)
		if err != nil {
			return err
		}
		if current != revision {
			return apierr.New(http.StatusConflict, apierr.CodePublicationChanged, "publication changed while checking the domain")
		}
		if connect {
			_, err = tx.ExecContext(ctx, `INSERT INTO publication_domains(publication_id,host,verified_until) VALUES(?,?,?)
 ON CONFLICT(publication_id) DO UPDATE SET host=excluded.host,verified_until=excluded.verified_until`, id, d.Host, s.now().Add(24*time.Hour).Unix())
			if err != nil && strings.Contains(err.Error(), "UNIQUE constraint") {
				return errDomain
			}
		} else {
			_, err = tx.ExecContext(ctx, "DELETE FROM publication_domains WHERE publication_id=?", id)
		}
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE publications SET revision=revision+1 WHERE id=?", id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: sp.WorkspaceID, Actor: actor, Action: audit.PublicationAccessChanged, TargetType: audit.TargetPublication, Target: id, Details: audit.Details{"access": "public", "domain_connected": connect}})
	})
	reply(w, r, http.StatusNoContent, nil, err)
}

func (s *Service) MaintainDomains(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		s.renewDomains(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) renewDomains(ctx context.Context) {
	var after int64
	for ctx.Err() == nil {
		var host string
		var until int64
		err := s.db.QueryRowContext(ctx, `SELECT publication_id,host,verified_until FROM publication_domains
 WHERE publication_id>? AND verified_until>? AND verified_until<=? ORDER BY publication_id LIMIT 1`, after, s.now().Unix(), s.now().Add(12*time.Hour).Unix()).Scan(&after, &host, &until)
		if err != nil {
			return
		}
		d, err := s.domain(host, after)
		if err == nil && s.proof(ctx, d) {
			_, _ = s.db.ExecContext(ctx, "UPDATE publication_domains SET verified_until=? WHERE publication_id=? AND host=? AND verified_until=?", s.now().Add(24*time.Hour).Unix(), after, host, until)
		}
	}
}
