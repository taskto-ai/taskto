package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/ratelimit"
)

type reauthProbe struct {
	e        *env
	ran      int
	fail     error
	needs    bool
	needsErr error
}

func newReauthProbe(t *testing.T) (*reauthProbe, *client) {
	t.Helper()
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	p := &reauthProbe{e: e, needs: true}
	if _, err := e.db.Exec(`CREATE TABLE reauth_probe (n INTEGER)`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	e.svc.Routes(mux)
	mux.Handle("POST /probe", CSRF(e.svc.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Password string `json:"password"`
			Code     string `json:"code"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		ok, err := e.svc.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) error {
			p.ran++
			if _, err := tx.ExecContext(ctx, `INSERT INTO reauth_probe(n) VALUES(1)`); err != nil {
				return err
			}
			return p.fail
		})
		switch {
		case err != nil:
			w.WriteHeader(http.StatusConflict)
		case ok:
			w.WriteHeader(http.StatusNoContent)
		}
	}))))
	mux.Handle("POST /probe-when", CSRF(e.svc.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Password string `json:"password"`
			Code     string `json:"code"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		ok, err := e.svc.ReauthenticateWhen(w, r, req.Password, req.Code,
			func(context.Context, *sql.Tx, int64) (bool, error) { return p.needs, p.needsErr },
			func(ctx context.Context, tx *sql.Tx, user int64) error {
				p.ran++
				_, err := tx.ExecContext(ctx, `INSERT INTO reauth_probe(n) VALUES(1)`)
				return err
			})
		switch {
		case err != nil:
			w.WriteHeader(http.StatusConflict)
		case ok:
			w.WriteHeader(http.StatusNoContent)
		}
	}))))
	e.h = e.svc.ClientAddr(CSRF(mux))
	return p, owner
}

func (p *reauthProbe) rows() int { return p.e.count(`SELECT count(*) FROM reauth_probe`) }

func (p *reauthProbe) call(c *client, password, code string) *httptest.ResponseRecorder {
	return c.do(http.MethodPost, "/probe", map[string]string{"password": password, "code": code})
}

func TestReauthenticateAsksForThePasswordAndChangesNothingWithoutIt(t *testing.T) {
	p, owner := newReauthProbe(t)
	expect(t, p.call(owner, "", ""), http.StatusBadRequest)
	rec := p.call(owner, "fake-wrong-password", "")
	expect(t, rec, http.StatusForbidden)
	if got := errCode(t, rec); got != "wrong_password" {
		t.Fatalf("code = %s", got)
	}
	if p.ran != 0 || p.rows() != 0 {
		t.Fatalf("the change ran %d times, %d rows", p.ran, p.rows())
	}
	expect(t, p.call(owner, ownerPassword, ""), http.StatusNoContent)
	if p.ran != 1 || p.rows() != 1 {
		t.Fatalf("ran %d, rows %d", p.ran, p.rows())
	}
}

func TestReauthenticateRefusesAnAccountWithNoPassword(t *testing.T) {
	p, owner := newReauthProbe(t)
	if _, err := p.e.db.Exec(`UPDATE users SET password_hash = ''`); err != nil {
		t.Fatal(err)
	}
	for _, password := range []string{"", ownerPassword} {
		rec := p.call(owner, password, "")
		expect(t, rec, http.StatusForbidden)
		if got := errCode(t, rec); got != "reauth_unavailable" {
			t.Fatalf("code = %s", got)
		}
	}
	if p.ran != 0 {
		t.Fatal("the change ran")
	}
}

func TestReauthenticateRefusesABearerHeader(t *testing.T) {
	p, owner := newReauthProbe(t)
	r := owner.req(http.MethodPost, "/probe", map[string]string{"password": ownerPassword})
	r.Header.Set("Authorization", "Bearer "+AccessTokenPrefix+"x")
	rec := owner.send(r)
	if rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}
	if p.ran != 0 {
		t.Fatal("the change ran")
	}
}

func TestReauthenticateAFailedChangeKeepsTheSecondFactorUsable(t *testing.T) {
	p, owner := newReauthProbe(t)
	two := p.e.turnOn(owner, ownerPassword)
	expect(t, p.call(owner, ownerPassword, ""), http.StatusForbidden)
	rec := p.call(owner, ownerPassword, wrongCode)
	expect(t, rec, http.StatusForbidden)
	if got := errCode(t, rec); got != "wrong_two_factor_code" {
		t.Fatalf("code = %s", got)
	}
	p.fail = errors.New("a late refusal")
	expect(t, p.call(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusConflict)
	if p.rows() != 0 {
		t.Fatal("a refused change left a row")
	}
	p.fail = nil
	expect(t, p.call(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusNoContent)
	expect(t, p.call(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusForbidden)
	p.e.nextStep()
	expect(t, p.call(owner, ownerPassword, two.codes[0]), http.StatusNoContent)
	expect(t, p.call(owner, ownerPassword, two.codes[0]), http.StatusForbidden)
	if p.ran != 3 || p.rows() != 2 {
		t.Fatalf("ran %d, rows %d", p.ran, p.rows())
	}
}

func TestReauthenticateReadsTheSecondFactorInTheWriteTransaction(t *testing.T) {
	p, owner := newReauthProbe(t)
	other := p.e.client()
	rec := other.login("owner@example.com", ownerPassword)
	expect(t, rec, http.StatusOK)
	var two tfa
	p.e.svc.hook = func(point string) {
		if point != "own-password-verified" {
			return
		}
		p.e.svc.hook = nil
		two = p.e.turnOn(other, ownerPassword)
	}
	t.Cleanup(func() { p.e.svc.hook = nil })
	rec = p.call(owner, ownerPassword, "")
	expect(t, rec, http.StatusForbidden)
	if got := errCode(t, rec); got != "wrong_two_factor_code" || p.ran != 0 {
		t.Fatalf("code = %s, ran %d", got, p.ran)
	}
	expect(t, p.call(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusNoContent)
}

func TestReauthenticateFailsWhenThePasswordChangesAfterTheCheck(t *testing.T) {
	p, owner := newReauthProbe(t)
	p.e.svc.hook = func(point string) {
		if point != "own-password-verified" {
			return
		}
		p.e.svc.hook = nil
		if _, err := p.e.db.Exec(`UPDATE users SET password_hash = password_hash || ''  || 'x'`); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { p.e.svc.hook = nil })
	rec := p.call(owner, ownerPassword, "")
	expect(t, rec, http.StatusConflict)
	if got := errCode(t, rec); got != "password_changed" || p.ran != 0 || p.rows() != 0 {
		t.Fatalf("code = %s, ran %d", got, p.ran)
	}
}

func TestReauthenticateFailsWhenTheSessionEndsAfterTheCheck(t *testing.T) {
	p, owner := newReauthProbe(t)
	p.e.svc.hook = func(point string) {
		if point != "own-password-verified" {
			return
		}
		p.e.svc.hook = nil
		if _, err := p.e.db.Exec(`DELETE FROM sessions`); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { p.e.svc.hook = nil })
	expect(t, p.call(owner, ownerPassword, ""), http.StatusUnauthorized)
	if p.ran != 0 || p.rows() != 0 {
		t.Fatalf("ran %d, rows %d", p.ran, p.rows())
	}
}

func TestReauthenticateSharesTheLoginBucketsAndKeepsMisses(t *testing.T) {
	p, owner := newReauthProbe(t)
	for range accountAndIPAttempts {
		expect(t, p.call(owner, "fake-wrong-password", ""), http.StatusForbidden)
	}
	rec := p.call(owner, ownerPassword, "")
	expect(t, rec, http.StatusTooManyRequests)
	if got := errCode(t, rec); got != "too_many_passwords" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("code = %s, retry-after %q", got, rec.Header().Get("Retry-After"))
	}
	rec = owner.do(http.MethodPost, "/api/me/two-factor/enrol", map[string]string{"password": ownerPassword})
	expect(t, rec, http.StatusTooManyRequests)
	p.e.advance(attemptWindow)
	expect(t, p.call(owner, ownerPassword, ""), http.StatusNoContent)
}

func TestReauthenticateNeedsNoCodeBudgetWithoutTheFactor(t *testing.T) {
	p, owner := newReauthProbe(t)
	for range codeAccountAndIPAttempts {
		p.e.svc.codePerAccountIP.Take("1|192.0.2.1")
	}
	expect(t, p.call(owner, ownerPassword, ""), http.StatusNoContent)
}

func TestReauthenticateKeepsWrongCodesUntilTheWindowEnds(t *testing.T) {
	p, owner := newReauthProbe(t)
	two := p.e.turnOn(owner, ownerPassword)
	for range codeAccountAndIPAttempts {
		expect(t, p.call(owner, ownerPassword, wrongCode), http.StatusForbidden)
	}
	rec := p.call(owner, ownerPassword, p.e.codeNow(two.secret))
	expect(t, rec, http.StatusTooManyRequests)
	if got := errCode(t, rec); got != "too_many_two_factor_codes" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("code = %s", got)
	}
	p.e.advance(attemptWindow)
	expect(t, p.call(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusNoContent)
}

func TestReauthenticateReadsTheSecondFactorAfterWaitingForTheWriteTransaction(t *testing.T) {
	p, owner := newReauthProbe(t)
	expect(t, owner.do(http.MethodPost, "/api/me/two-factor/enrol", map[string]string{"password": ownerPassword}), http.StatusOK)
	p.e.svc.hook = func(point string) {
		if point != "own-password-verified" {
			return
		}
		p.e.svc.hook = nil
		var tx *sql.Tx
		var err error
		dbtest.Apart(func() { tx, err = p.e.db.BeginTx(t.Context(), nil) })
		if err != nil {
			t.Error(err)
			return
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			if _, err := tx.Exec(`UPDATE user_totp SET enabled_at = '2026-01-01T00:00:00Z'`); err != nil {
				t.Error(err)
			}
			if err := tx.Commit(); err != nil {
				t.Error(err)
			}
		}()
	}
	t.Cleanup(func() { p.e.svc.hook = nil })
	rec := p.call(owner, ownerPassword, "")
	expect(t, rec, http.StatusForbidden)
	if got := errCode(t, rec); got != "wrong_two_factor_code" || p.ran != 0 || p.rows() != 0 {
		t.Fatalf("code = %s, ran %d, rows %d", got, p.ran, p.rows())
	}
}

func TestReauthenticateWrongCodesAlsoLimitTheOtherSecondFactorRoutes(t *testing.T) {
	p, owner := newReauthProbe(t)
	two := p.e.turnOn(owner, ownerPassword)
	for range codeAccountAndIPAttempts {
		expect(t, p.call(owner, ownerPassword, wrongCode), http.StatusForbidden)
	}
	rec := owner.do(http.MethodPost, "/api/me/two-factor/recovery-codes", map[string]string{"password": ownerPassword, "code": p.e.codeNow(two.secret)})
	expect(t, rec, http.StatusTooManyRequests)
	if got := errCode(t, rec); got != "too_many_two_factor_codes" {
		t.Fatalf("code = %s", got)
	}
}

func TestReauthenticateSharesEachCodeBudgetWithTheOtherSecondFactorRoutes(t *testing.T) {
	for _, c := range []struct {
		name     string
		attempts int
		limiter  func(*Service) *ratelimit.Limiter
		key      string
	}{
		{"address", codeIPAttempts, func(s *Service) *ratelimit.Limiter { return s.codePerIP }, "192.0.2.1"},
		{"account and address", codeAccountAndIPAttempts, func(s *Service) *ratelimit.Limiter { return s.codePerAccountIP }, "1|192.0.2.1"},
		{"account", codeAccountAttempts, func(s *Service) *ratelimit.Limiter { return s.codePerAccount }, "1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, owner := newReauthProbe(t)
			two := p.e.turnOn(owner, ownerPassword)
			for range c.attempts {
				c.limiter(p.e.svc).Take(c.key)
			}
			rec := p.call(owner, ownerPassword, p.e.codeNow(two.secret))
			expect(t, rec, http.StatusTooManyRequests)
			if got := errCode(t, rec); got != "too_many_two_factor_codes" || p.ran != 0 {
				t.Fatalf("code = %s, ran %d", got, p.ran)
			}
			expect(t, owner.do(http.MethodPost, "/api/me/two-factor/recovery-codes", map[string]string{"password": ownerPassword, "code": p.e.codeNow(two.secret)}), http.StatusTooManyRequests)
		})
	}
}

func (p *reauthProbe) callWhen(c *client, password, code string) *httptest.ResponseRecorder {
	return c.do(http.MethodPost, "/probe-when", map[string]string{"password": password, "code": code})
}

func TestReauthenticateWhenASecondStepIsNotNeededTheCodeIsNotSpentAndTheChangeStillRuns(t *testing.T) {
	p, owner := newReauthProbe(t)
	two := p.e.turnOn(owner, ownerPassword)
	p.needs = false
	expect(t, p.callWhen(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusNoContent)
	p.needs = true
	expect(t, p.callWhen(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusNoContent)
	if p.ran != 2 || p.rows() != 2 {
		t.Fatalf("ran %d, rows %d", p.ran, p.rows())
	}
}

func TestReauthenticateWhenASecondStepIsNotNeededNoCodeIsAskedAndTheLimitsAreUntouched(t *testing.T) {
	p, owner := newReauthProbe(t)
	two := p.e.turnOn(owner, ownerPassword)
	p.needs = false
	for range 20 {
		expect(t, p.callWhen(owner, ownerPassword, wrongCode), http.StatusNoContent)
	}
	p.needs = true
	expect(t, p.callWhen(owner, ownerPassword, wrongCode), http.StatusForbidden)
	expect(t, p.callWhen(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusNoContent)
}

func TestReauthenticateWhenASecondStepIsNeededARealChangeStillAsksForIt(t *testing.T) {
	p, owner := newReauthProbe(t)
	p.e.turnOn(owner, ownerPassword)
	expect(t, p.callWhen(owner, ownerPassword, ""), http.StatusForbidden)
	expect(t, p.callWhen(owner, ownerPassword, wrongCode), http.StatusForbidden)
	if p.ran != 0 || p.rows() != 0 {
		t.Fatalf("ran %d, rows %d", p.ran, p.rows())
	}
}

func TestReauthenticateWhenTheQuestionFailsItsErrorIsTheCallersAndNothingRuns(t *testing.T) {
	p, owner := newReauthProbe(t)
	two := p.e.turnOn(owner, ownerPassword)
	p.needsErr = errors.New("the computer is gone")
	expect(t, p.callWhen(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusConflict)
	p.needsErr = nil
	if p.ran != 0 || p.rows() != 0 {
		t.Fatalf("ran %d, rows %d", p.ran, p.rows())
	}
	expect(t, p.callWhen(owner, ownerPassword, p.e.codeNow(two.secret)), http.StatusNoContent)
}
