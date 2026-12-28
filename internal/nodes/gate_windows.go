package nodes

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/eventlog"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winpipe"
	"taskto.ai/taskto/internal/winsec"
)

type windowsGate struct {
	dir     string
	policy  winsec.Private
	reads   sync.Mutex
	failure func()
}

func checkGateToken(token windows.Token, expected *windows.SID, ordinary func(windows.Token) error) (*windows.SID, error) {
	if ordinary == nil || ordinary(token) != nil {
		return nil, errGateRecord
	}
	sid, err := winsec.UserSID(token)
	if err != nil || expected == nil || !sid.Equals(expected) || privcheck.Administrator(token) {
		return nil, errGateRecord
	}
	session, err := privcheck.Session(token)
	if err != nil || session != 0 {
		return nil, errGateRecord
	}
	return sid, nil
}

func openWindowsGate(expected *windows.SID) (*windowsGate, error) {
	sid, err := checkGateToken(windows.GetCurrentProcessToken(), expected, privcheck.Ordinary)
	if err != nil {
		return nil, err
	}
	host, err := windows.ComputerName()
	if err != nil {
		return nil, errGateRecord
	}
	account, domain, kind, err := sid.LookupAccount("")
	if err != nil || kind != windows.SidTypeUser || !strings.EqualFold(domain, host) || !strings.EqualFold(account, "taskto-node") {
		return nil, errGateRecord
	}
	data, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return nil, errGateRecord
	}
	root := filepath.Join(data, "taskto")
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil || winsec.CheckOwnedDir(root, system) != nil {
		return nil, errGateRecord
	}
	g := &windowsGate{dir: filepath.Join(root, "node-gate"), policy: winsec.Private{Owner: sid, Gate: true}}
	if g.policy.CheckDir(g.dir) != nil {
		return nil, errGateRecord
	}
	g.failure = func() {
		logger, err := eventlog.Open("taskto-node")
		if err != nil {
			return
		}
		defer logger.Close()
		_ = logger.Warning(1, "gate_unavailable")
	}
	return g, nil
}

func (g *windowsGate) lock() (func(), error) {
	file, err := g.policy.Lock(g.dir, "pair.lock")
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, errGatePairBusy
	}
	if errors.Is(err, winsec.ErrFolderBusy) {
		return nil, errGateFolderBusy
	}
	if err != nil {
		return nil, errGateRecord
	}
	return func() { _ = file.Close() }, nil
}

func (g *windowsGate) exists() (bool, error) {
	f, err := g.policy.Open(g.dir, "credential")
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return false, nil
	}
	if err != nil {
		return false, errGateRecord
	}
	return true, f.Close()
}

func (g *windowsGate) write(record string) error {
	if _, err := parseGateRecord([]byte(record)); err != nil {
		return errGateRecord
	}
	if err := g.policy.WriteNew(g.dir, "credential", []byte(record)); err != nil {
		return errGateRecord
	}
	return nil
}

func (g *windowsGate) load() (gateRecord, recordState) {
	g.reads.Lock()
	defer g.reads.Unlock()
	unlock, err := g.lock()
	if lockBusy(err) {
		return gateRecord{}, recordBusy
	}
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	defer unlock()
	f, err := g.policy.Open(g.dir, "credential")
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return gateRecord{}, recordUnpaired
	}
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return gateRecord{}, recordBusy
	}
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, gateRecordLimit+1))
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	record, err := parseGateRecord(data)
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	return record, recordPaired
}

func (g *windowsGate) writeStatus(status GateStatus) error {
	if !slices.Contains(tunnelCodes, status.Tunnel) || status.Written.IsZero() {
		return errGateRecord
	}
	if g.policy.Gate {
		status.Server, status.Node = "", 0
	}
	data, err := json.Marshal(struct {
		Server  string     `json:"server,omitempty"`
		Tunnel  TunnelCode `json:"tunnel"`
		Written string     `json:"written"`
		Node    int64      `json:"node,omitempty"`
	}{status.Server, status.Tunnel, status.Written.UTC().Format(time.RFC3339), status.Node})
	if err != nil {
		return errGateRecord
	}
	return g.policy.Replace(g.dir, "status.json", data)
}

func (g *windowsGate) servePair(ctx context.Context, request io.Reader, reply io.Writer) error {
	for seq := uint64(1); seq != 0; seq++ {
		body, err := readPairFrame(request)
		if err != nil {
			return errPairRequest
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		status, phrase := pairFailed, ""
		if req, err := decodePairRequest(body); err == nil {
			status, phrase = redeemAndKeep(ctx, g, req, redeemPairing)
		}
		response, err := encodePairReply(status, phrase)
		if err != nil {
			return errPairRequest
		}
		if _, err := reply.Write(append(binary.BigEndian.AppendUint64(nil, seq), response...)); err != nil {
			return errPairRequest
		}
	}
	return errPairRequest
}

func (g *windowsGate) tunnel() gateTunnel {
	report := func(string) {
		if g.failure != nil {
			g.failure()
		}
	}
	return gateTunnel{
		status: newGateStatusKeeper(g.writeStatus, report, time.Now), load: g.load,
		dial: productionTunnelEndpoint().dial,
		sleep: func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		},
		jitter: tunnelJitter, report: report, idle: tunnelIdleLimit, now: time.Now, relay: productionGateRelay(g.load),
	}
}

func (g *windowsGate) serve(ctx context.Context, peer net.Conn, req io.ReadCloser, reply io.WriteCloser) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	end := make(chan struct{}, 2)
	go func() { _ = g.servePair(ctx, req, reply); end <- struct{}{} }()
	go func() { _ = g.tunnel().run(ctx, peer); end <- struct{}{} }()
	finished := 0
	select {
	case <-end:
		finished++
	case <-ctx.Done():
	}
	cancel()
	_ = peer.Close()
	_ = req.Close()
	_ = reply.Close()
	for ; finished < 2; finished++ {
		<-end
	}
	return errGateRecord
}

func WindowsGate(ctx context.Context, gate, person *windows.SID, name string, bootstrap func(context.Context) (winpipe.Identity, error), request, reply *os.File) error {
	if request == nil || reply == nil || bootstrap == nil {
		return errGateRecord
	}
	defer request.Close()
	defer reply.Close()
	for _, f := range []*os.File{request, reply} {
		kind, err := windows.GetFileType(windows.Handle(f.Fd()))
		if err != nil || kind != windows.FILE_TYPE_PIPE {
			return errGateRecord
		}
	}
	g, err := openWindowsGate(gate)
	if err != nil {
		return errGateRecord
	}
	listener, err := winpipe.Listen(name, person)
	if err != nil {
		return errGateRecord
	}
	defer listener.Close()
	startup, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	id, err := bootstrap(startup)
	if err != nil {
		return errGateRecord
	}
	peer, err := listener.Accept(startup, id)
	if err != nil {
		return errGateRecord
	}
	defer peer.Close()
	if err := exchangeWindowsVersion(peer, GateVersion, true); err != nil {
		return err
	}
	return g.serve(ctx, peer, request, reply)
}

func exchangeWindowsVersion(peer net.Conn, version string, gate bool) error {
	if version == "" || version == "unknown" || len(version) > 128 || peer.SetDeadline(time.Now().Add(5*time.Second)) != nil {
		return errTunnelProtocol
	}
	send := func() error { return writePairFrame(peer, []byte(version)) }
	receive := func() error {
		frame, err := readPairFrame(peer)
		if err != nil || string(frame) != version {
			return errTunnelProtocol
		}
		return nil
	}
	first, second := send, receive
	if !gate {
		first, second = second, first
	}
	if first() != nil || second() != nil || peer.SetDeadline(time.Time{}) != nil {
		return errTunnelProtocol
	}
	return nil
}
