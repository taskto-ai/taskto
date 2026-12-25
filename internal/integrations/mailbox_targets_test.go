package integrations

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/inbound"
)

const bodyField, bodySet = `,{"name":"body","type":"string"}`, `,"body":{"from":"body"}`

func (m *mailRig) renameSlot(a *mailApp, slot string) {
	m.t.Helper()
	var def any
	raw := strings.Replace(fmt.Sprintf(mailAppJSON, "", ""), `"inbox":{"kind"`, `"`+slot+`":{"kind"`, 1)
	if err := json.Unmarshal([]byte(raw), &def); err != nil {
		m.t.Fatal(err)
	}
	rec := m.owner.do(http.MethodPatch, a.path, map[string]any{"definition": def, "version": a.version})
	expect(m.t, rec, http.StatusOK)
	a.version = decode[apps.App](m.t, rec).Version
	a.slot = slot
}

func (m *mailRig) rollback(a *mailApp, release int) {
	m.t.Helper()
	rec := m.owner.do(http.MethodPost, a.path+"/rollback", map[string]any{"version": a.version, "release": release})
	expect(m.t, rec, http.StatusOK)
	a.version = decode[apps.App](m.t, rec).Version
}

func (m *mailRig) allowSpace(allowed bool) {
	m.t.Helper()
	q := `DELETE FROM integration_spaces WHERE integration_id = ? AND space_id = ?`
	if allowed {
		q = `INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`
	}
	if _, err := m.db.Exec(q, m.in.ID, m.space); err != nil {
		m.t.Fatal(err)
	}
}

func TestAnApprovedDraftThatWasNeverLiveIsNotAStart(t *testing.T) {
	m := newMailRig(t)
	app := m.draft("Inbox")
	m.approve(app)
	m.approvedAt(app, ago(10*24*time.Hour))
	m.arrive("INBOX", "five days ago", ago(5*24*time.Hour))
	m.change(app, bodyField, bodySet)
	m.approve(app)
	m.approvedAt(app, ago(time.Hour))
	m.publish(app)
	m.arrive("INBOX", "after", ago(time.Minute))
	m.poll()
	m.holds(app, "after")
}

func TestMailFromWhileTheLiveContractWasRevokedStaysOut(t *testing.T) {
	t.Run("an approved draft stands", func(t *testing.T) {
		m := newMailRig(t)
		app := m.live("Inbox", ago(6*time.Hour))
		m.poll()
		m.polledAt(ago(3 * time.Hour))
		live := *app
		m.change(app, bodyField, bodySet)
		m.approve(app)
		m.approvedAt(app, ago(4*time.Hour))
		m.revoke(&live)
		m.approvedAt(&live, ago(3*time.Hour))
		m.arrive("INBOX", "while revoked", ago(2*time.Hour))
		m.change(app, "", "")
		m.approve(app)
		m.approvedAt(app, ago(time.Hour))
		m.arrive("INBOX", "again", ago(time.Minute))
		m.poll()
		m.holds(app, "again")
	})
	t.Run("the slot was renamed", func(t *testing.T) {
		m := newMailRig(t)
		app := m.live("Inbox", ago(6*time.Hour))
		m.poll()
		m.renameSlot(app, "mailbox")
		m.approve(app)
		m.publish(app)
		m.approvedAt(app, ago(5*time.Hour))
		m.polledAt(ago(3 * time.Hour))
		m.revoke(app)
		m.approvedAt(app, ago(3*time.Hour))
		m.arrive("INBOX", "while revoked", ago(2*time.Hour))
		m.approve(app)
		m.approvedAt(app, ago(time.Hour))
		m.arrive("INBOX", "again", ago(time.Minute))
		m.poll()
		m.holds(app, "again")
	})
}

func TestAnAppThatKeepsReadingKeepsItsStart(t *testing.T) {
	for name, next := range map[string]func(*mailRig, *mailApp){
		"another slot": func(m *mailRig, app *mailApp) {
			m.renameSlot(app, "mailbox")
			m.approve(app)
			m.publish(app)
		},
		"two contracts later": func(m *mailRig, app *mailApp) {
			m.change(app, bodyField, bodySet)
			m.approve(app)
			m.publish(app)
			m.approvedAt(app, ago(2*time.Hour))
			m.renameSlot(app, "mailbox")
			m.approve(app)
			m.publish(app)
		},
		"a rollback to a contract approved again": func(m *mailRig, app *mailApp) {
			first := *app
			m.change(app, bodyField, bodySet)
			m.approve(app)
			m.publish(app)
			m.approvedAt(app, ago(2*time.Hour))
			m.revoke(&first)
			m.change(app, "", "")
			m.approve(app)
			m.rollback(app, 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMailRig(t)
			app := m.live("Inbox", ago(6*time.Hour))
			m.poll()
			m.polledAt(ago(5 * time.Hour))
			m.arrive("INBOX", "between", ago(3*time.Hour))
			next(m, app)
			m.approvedAt(app, ago(time.Hour))
			m.poll()
			m.holds(app, "between")
		})
	}
}

func TestAnAppThatStoppedReadingStartsAtItsNextApproval(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(6*time.Hour))
	m.poll()
	m.polledAt(ago(5 * time.Hour))
	var def map[string]any
	if err := json.Unmarshal(fmt.Appendf(nil, mailAppJSON, "", ""), &def); err != nil {
		t.Fatal(err)
	}
	delete(def, "integrations")
	rec := m.owner.do(http.MethodPatch, app.path, map[string]any{"definition": def, "version": app.version})
	expect(t, rec, http.StatusOK)
	app.version = decode[apps.App](t, rec).Version
	m.publish(app)
	m.arrive("INBOX", "while it read nothing", ago(3*time.Hour))
	m.change(app, bodyField, bodySet)
	m.approve(app)
	m.publish(app)
	m.approvedAt(app, ago(time.Hour))
	m.arrive("INBOX", "again", ago(time.Minute))
	m.poll()
	m.holds(app, "again")
}

func TestASecondAppGetsNoMailFromBeforeItsApproval(t *testing.T) {
	t.Run("after an outage", func(t *testing.T) {
		m := newMailRig(t)
		first := m.live("First", ago(48*time.Hour))
		m.poll()
		m.polledAt(ago(24 * time.Hour))
		m.arrive("INBOX", "ten hours ago", ago(10*time.Hour))
		second := m.live("Second", ago(time.Hour))
		m.arrive("INBOX", "just now", ago(time.Minute))
		m.poll()
		m.holds(first, "ten hours ago", "just now")
		m.holds(second, "just now")
	})
	t.Run("while the first catches up", func(t *testing.T) {
		m := newMailRig(t)
		first := m.live("First", ago(48*time.Hour))
		all := []string{}
		for i := range 2*maxIMAPPollMessages + 5 {
			all = append(all, fmt.Sprintf("backlog %02d", i))
			m.arrive("INBOX", all[i], ago(24*time.Hour))
		}
		m.poll()
		second := m.live("Second", ago(time.Hour))
		m.arrive("INBOX", "just now", ago(time.Minute))
		m.poll()
		m.poll()
		m.holds(first, append(all, "just now")...)
		m.holds(second, "just now")
	})
	t.Run("the first was approved long before it was published", func(t *testing.T) {
		m := newMailRig(t)
		first := m.draft("First")
		m.approve(first)
		m.approvedAt(first, ago(60*24*time.Hour))
		m.arrive("INBOX", "seven weeks ago", ago(50*24*time.Hour))
		m.publish(first)
		second := m.live("Second", ago(time.Hour))
		m.arrive("INBOX", "just now", ago(time.Minute))
		m.poll()
		m.holds(first, "seven weeks ago", "just now")
		m.holds(second, "just now")
	})
}

func TestAMailServerClockThatIsWrongLosesNoMailOnceTheMailboxWasRead(t *testing.T) {
	m := newMailRig(t)
	first := m.live("First", ago(time.Minute))
	second := m.live("Second", ago(30*time.Second))
	m.poll()
	m.arrive("INBOX", "a day behind", ago(24*time.Hour))
	m.arrive("INBOX", "a day ahead", ago(-24*time.Hour))
	m.poll()
	m.holds(first, "a day behind", "a day ahead")
	m.holds(second, "a day behind", "a day ahead")
}

func TestANewAppDoesNotTurnOldDatedMailAwayFromTheOthers(t *testing.T) {
	m := newMailRig(t)
	first := m.live("First", ago(2*time.Hour))
	m.poll()
	m.polledAt(ago(time.Hour))
	second := m.live("Second", ago(time.Minute))
	m.arrive("INBOX", "moved in", ago(24*time.Hour))
	m.poll()
	m.holds(first, "moved in")
	m.holds(second)
}

func TestAContractForAnotherMailboxStartsAtItsOwnApproval(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(6*time.Hour))
	m.poll()
	m.in = m.create(m.owner, m.ws, map[string]any{"provider": emailProvider, "name": "other", "settings": mailSettings("INBOX"), "secrets": map[string]string{"password": "password"}})
	m.allowSpace(true)
	m.arrive("INBOX", "before the other mailbox was approved", ago(3*time.Hour))
	m.change(app, bodyField, bodySet)
	m.approve(app)
	m.publish(app)
	m.approvedAt(app, ago(time.Hour))
	m.arrive("INBOX", "after", ago(time.Minute))
	m.poll()
	m.holds(app, "after")
}

func TestReplySettingsKeepTheUnreadMail(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(6*time.Hour))
	m.poll()
	m.polledAt(ago(2 * time.Hour))
	m.arrive("INBOX", "unread", ago(time.Hour))
	s := mailSettings("INBOX")
	s["smtp_host"], s["smtp_port"], s["from_address"] = "smtp.example.com", "587", "user@example.com"
	m.set(map[string]any{"settings": s, "secrets": map[string]string{"password": "password"}})
	m.poll()
	m.holds(app, "unread")
}

func TestMailWhileTheSpaceWasNotAllowedIsReadOnceItIsAgain(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(6*time.Hour))
	m.poll()
	m.polledAt(ago(3 * time.Hour))
	m.allowSpace(false)
	if err := m.svc.pollMailboxWith(t.Context(), m.ws, m.in.ID, m.open); !errors.Is(err, errMessageTargetLost) {
		t.Fatal(err)
	}
	m.arrive("INBOX", "between", ago(2*time.Hour))
	m.allowSpace(true)
	m.poll()
	m.holds(app, "between")
}

func TestMailFromTheApprovalOnIsReadAtALatePublication(t *testing.T) {
	m := newMailRig(t)
	app := m.draft("Inbox")
	m.approve(app)
	m.approvedAt(app, ago(60*24*time.Hour))
	m.arrive("INBOX", "before the approval", ago(61*24*time.Hour))
	m.arrive("INBOX", "seven weeks ago", ago(50*24*time.Hour))
	m.publish(app)
	m.poll()
	m.holds(app, "seven weeks ago")
}

func TestAnAppPublishedLateGetsWhatTheMailboxHasNotReadYet(t *testing.T) {
	m := newMailRig(t)
	first := m.live("First", ago(6*time.Hour))
	second := m.draft("Second")
	m.approve(second)
	m.approvedAt(second, ago(5*time.Hour))
	m.arrive("INBOX", "read for the first app", ago(4*time.Hour))
	m.poll()
	m.polledAt(ago(3 * time.Hour))
	m.arrive("INBOX", "not read yet", ago(2*time.Hour))
	m.publish(second)
	m.poll()
	m.holds(first, "read for the first app", "not read yet")
	m.holds(second, "not read yet")
}

func TestTheStartIsTheSameInEveryTimeZone(t *testing.T) {
	start := time.Date(2026, 3, 10, 0, 30, 0, 700e6, time.UTC)
	for _, offset := range []int{-12, 0, 14} {
		m := newMailRig(t)
		zone := time.FixedZone("mail server", offset*3600)
		m.arrive("INBOX", "a second before", start.Add(-time.Second).In(zone))
		m.arrive("INBOX", "a second after", start.Add(time.Second).In(zone))
		app := m.live("Inbox", start)
		m.poll()
		m.holds(app, "a second after")
	}
}

func TestTheSearchReachesADayBeforeTheStart(t *testing.T) {
	m := newMailRig(t)
	zone := time.FixedZone("mail server", -12*3600)
	start := time.Date(2026, 3, 10, 0, 30, 0, 0, time.UTC)
	m.arrive("INBOX", "still yesterday there", start.Add(time.Hour).In(zone))
	app := m.live("Inbox", start)
	m.poll()
	m.holds(app, "still yesterday there")
}

func TestAnAppApprovedWhileANormalPollReadsWaitsForTheDates(t *testing.T) {
	m := newMailRig(t)
	first := m.live("First", ago(6*time.Hour))
	m.poll()
	m.polledAt(ago(5 * time.Hour))
	m.arrive("INBOX", "ten minutes ago", ago(10*time.Minute))
	var second *mailApp
	err := m.svc.pollMailboxWith(t.Context(), m.ws, m.in.ID, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
		second = m.live("Second", ago(time.Hour))
		return m.open(ctx, c)
	})
	if !errors.Is(err, errMessageTargetLost) {
		t.Fatalf("poll across an approval: %v", err)
	}
	m.poll()
	m.holds(first, "ten minutes ago")
	m.holds(second, "ten minutes ago")
}

func TestAServerThatGivesNoArrivalTimeSavesNothingWhenItMatters(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(time.Hour))
	m.arrive("INBOX", "of unknown age", ago(time.Minute))
	host, port := undatedServer(t, m)
	poll := func() error {
		return m.svc.pollMailboxWith(t.Context(), m.ws, m.in.ID, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
			return m.client.openPoll(ctx, host, port, c.Settings["username"], c.Extra["password"].Reveal(), c.Settings["folder"])
		})
	}
	if err := poll(); !errors.Is(err, errIMAPFetch) {
		t.Fatalf("a poll with no arrival time: %v", err)
	}
	snapshot, err := m.store.imapSnapshot(t.Context(), m.ws, m.in.ID)
	if err != nil || snapshot.Cursor != nil {
		t.Fatalf("cursor %+v, %v", snapshot.Cursor, err)
	}
	m.poll()
	m.holds(app, "of unknown age")
	m.arrive("INBOX", "read as before", ago(time.Minute))
	if err := poll(); err != nil {
		t.Fatalf("a normal poll asked for an arrival time: %v", err)
	}
	m.svc.drainMessages(t.Context())
	m.holds(app, "of unknown age", "read as before")
}

func undatedServer(t *testing.T, m *mailRig) (host, port string) {
	t.Helper()
	cert := httptest.NewTLSServer(nil)
	pair := cert.TLS.Certificates[0]
	cert.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	var open sync.WaitGroup
	open.Go(func() {
		for {
			in, err := listener.Accept()
			if err != nil {
				return
			}
			open.Go(func() { relayUndated(in, net.JoinHostPort(m.host, m.port), m.client.roots) })
		}
	})
	t.Cleanup(func() { _ = listener.Close(); open.Wait() })
	host, port, err = net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return host, port
}

var arrivalTime = regexp.MustCompile(` ?INTERNALDATE "[^"]*"`)

func relayUndated(in net.Conn, address string, roots *x509.CertPool) {
	defer in.Close()
	out, err := tls.Dial("tcp", address, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
	if err != nil {
		return
	}
	defer out.Close()
	var requests sync.WaitGroup
	requests.Go(func() { _, _ = io.Copy(out, in); _ = out.Close() })
	lines := bufio.NewReader(out)
	for {
		line, err := lines.ReadString('\n')
		if _, werr := io.WriteString(in, arrivalTime.ReplaceAllString(line, "")); err != nil || werr != nil {
			break
		}
	}
	_ = in.Close()
	requests.Wait()
}

type interruptedPoll struct {
	mailboxPoll
	left int
}

func (p *interruptedPoll) fetch(uid uint32, now time.Time) (inbound.Message, error) {
	if p.left == 0 {
		return inbound.Message{}, errIMAPFetch
	}
	p.left--
	return p.mailboxPoll.fetch(uid, now)
}

func TestAFirstPollThatFailsHalfwayKeepsWhatItRead(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(time.Hour))
	want := []string{"one", "two", "three", "four"}
	for _, subject := range want {
		m.arrive("INBOX", subject, ago(time.Minute))
	}
	err := m.svc.pollMailboxWith(t.Context(), m.ws, m.in.ID, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
		box, err := m.open(ctx, c)
		return &interruptedPoll{mailboxPoll: box, left: 2}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	m.svc.drainMessages(t.Context())
	m.holds(app, "one", "two")
	m.poll()
	m.holds(app, slices.Clone(want)...)
}
