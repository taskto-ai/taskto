package winsupervisor

import (
	"context"
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

var ErrSession = errors.New("no verified Windows sign-in")

type Session struct {
	ID    uint32
	Logon string
	Token windows.Token
}

func (s Session) close() {
	if s.Token != 0 {
		_ = s.Token.Close()
	}
}

func (s Session) same(other Session) bool {
	return s.ID != 0 && s.Logon != "" && s.ID == other.ID && s.Logon == other.Logon
}

func logon(token windows.Token, person *windows.SID, id uint32) (Session, error) {
	if person == nil || id == 0 || id == ^uint32(0) {
		return Session{}, ErrSession
	}
	user, err := winsec.UserSID(token)
	if err != nil || !user.Equals(person) {
		return Session{}, ErrSession
	}
	actual, err := privcheck.Session(token)
	if err != nil || actual != id || privcheck.CheckNode(token) != nil {
		return Session{}, ErrSession
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return Session{}, err
	}
	for _, g := range groups.AllGroups() {
		if g.Attributes&windows.SE_GROUP_LOGON_ID == windows.SE_GROUP_LOGON_ID && g.Attributes&windows.SE_GROUP_ENABLED != 0 && g.Sid.IsWellKnown(windows.WinLogonIdsSid) {
			return Session{ID: id, Logon: g.Sid.String(), Token: token}, nil
		}
	}
	return Session{}, ErrSession
}

func selectSession(rows []windows.WTS_SESSION_INFO, query func(uint32) (Session, error), previous Session) Session {
	var first Session
	for _, row := range rows {
		if row.SessionID == 0 || (row.State != windows.WTSActive && row.State != windows.WTSDisconnected && row.State != windows.WTSConnected) {
			continue
		}
		current, err := query(row.SessionID)
		if err != nil {
			continue
		}
		if current.same(previous) {
			first.close()
			return current
		}
		if first.ID == 0 || current.ID < first.ID {
			first.close()
			first = current
		} else {
			current.close()
		}
	}
	return first
}

func signedIn(person *windows.SID, previous Session) Session {
	var rows *windows.WTS_SESSION_INFO
	var count uint32
	if windows.WTSEnumerateSessions(0, 0, 1, &rows, &count) != nil {
		return Session{}
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(rows)))
	return selectSession(unsafe.Slice(rows, count), func(id uint32) (Session, error) {
		var token windows.Token
		if err := windows.WTSQueryUserToken(id, &token); err != nil {
			return Session{}, err
		}
		s, err := logon(token, person, id)
		if err != nil {
			_ = token.Close()
		}
		return s, err
	}, previous)
}

type runPair func(context.Context, Session)
type service struct {
	find func(Session) Session
	run  runPair
}

func Run(person *windows.SID, run func(context.Context, Session)) error {
	ok, err := svc.IsWindowsService()
	user, check := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil || !ok || check != nil || !user.IsWellKnown(windows.WinLocalSystemSid) || person == nil || !person.IsValid() || run == nil {
		return ErrSession
	}
	return svc.Run("taskto-node", service{find: func(previous Session) Session { return signedIn(person, previous) }, run: run})
}

func (s service) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() { defer close(done); s.supervise(ctx, changes) }()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptSessionChange}
	status <- running
	for {
		req, ok := <-requests
		if !ok || req.Cmd == svc.Stop || req.Cmd == svc.Shutdown {
			status <- svc.Status{State: svc.StopPending}
			cancel()
			<-done
			return false, 0
		}
		switch req.Cmd {
		case svc.Interrogate:
			status <- running
		case svc.SessionChange:
			select {
			case changes <- struct{}{}:
			default:
			}
		}
	}
}

func restartDelay(delay, runtime time.Duration) time.Duration {
	if runtime >= time.Minute || delay == 0 {
		return time.Second
	}
	return min(delay*2, 30*time.Second)
}

func (s service) supervise(ctx context.Context, changes <-chan struct{}) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	var active Session
	var stop context.CancelFunc
	var exited chan struct{}
	var started, retry time.Time
	var delay time.Duration
	var wake <-chan time.Time
	shutdown := func() {
		if exited != nil {
			stop()
			<-exited
			active.close()
			active.Token = 0
			exited = nil
		}
	}
	defer shutdown()
	for ctx.Err() == nil {
		current := s.find(active)
		if !current.same(active) {
			shutdown()
			active = Session{}
			retry = time.Time{}
			delay = 0
			wake = nil
		}
		if current.ID != 0 && exited == nil && !time.Now().Before(retry) && ctx.Err() == nil {
			active = current
			started = time.Now()
			child, cancel := context.WithCancel(ctx)
			stop = cancel
			exited = make(chan struct{})
			go func(done chan struct{}) { defer close(done); s.run(child, current) }(exited)
		} else {
			current.close()
		}
		select {
		case <-ctx.Done():
			return
		case <-changes:
		case <-tick.C:
		case <-wake:
			wake = nil
		case <-exited:
			shutdown()
			delay = restartDelay(delay, time.Since(started))
			retry = time.Now().Add(delay)
			wake = time.After(delay)
		}
	}
}
