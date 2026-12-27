package nodes

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type heldReader struct {
	net.Conn
	mu   sync.Mutex
	held chan struct{}
}

func (c *heldReader) hold() (release func()) {
	held := make(chan struct{})
	c.mu.Lock()
	c.held = held
	c.mu.Unlock()
	return func() { close(held) }
}

func (c *heldReader) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	held := c.held
	c.mu.Unlock()
	if held != nil {
		<-held
	}
	return n, err
}

func bigReplies() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/health", healthy())
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		_, _ = w.Write(make([]byte, size))
	})
	return mux
}

type windowEnv struct {
	t    *testing.T
	cc   *http.ClientConn
	slow *heldReader
}

func inTunnel(t *testing.T, test func(e *windowEnv)) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		gateEnd, nodeEnd := net.Pipe()
		gateTunnelEnd, serverEnd := net.Pipe()
		var ends sync.WaitGroup
		ends.Go(func() { _ = serveNodeTunnels(ctx, nodeEnd, bigReplies(), nil, linkLimits{}) })
		link := newGateLink(gateEnd, time.Hour, linkLimits{})
		ends.Go(func() { _ = link.readLoop(ctx) })
		ends.Go(func() { _, _ = link.carry(ctx, gateTunnelEnd, time.Now) })
		slow := &heldReader{Conn: serverEnd}
		cc, err := tunnelClient(ctx, slow)
		if err != nil {
			t.Fatal(err)
		}
		e := &windowEnv{t: t, cc: cc, slow: slow}
		e.healthy()
		test(e)
		_ = cc.Close()
		_ = serverEnd.Close()
		cancel()
		ends.Wait()
	})
}

func (e *windowEnv) healthy() {
	e.t.Helper()
	if err := fetchHealth(e.t.Context(), e.cc, 5*time.Second); err != nil {
		e.t.Fatalf("the tunnel does not answer: %v", err)
	}
}

func (e *windowEnv) ask(size int) (*http.Response, error) {
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodGet, "http://node/big?size="+strconv.Itoa(size), nil)
	if err != nil {
		return nil, err
	}
	return e.cc.RoundTrip(req)
}

func (e *windowEnv) read(size int) error {
	resp, err := e.ask(size)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	if err == nil && n != int64(size) {
		err = errors.New("the reply has " + strconv.FormatInt(n, 10) + " bytes")
	}
	return err
}

func TestRepliesFasterThanTheUplinkKeepTheTunnel(t *testing.T) {
	for name, replies := range map[string]int{"one large reply": 1, "several at once": 8} {
		t.Run(name, func(t *testing.T) {
			inTunnel(t, func(e *windowEnv) {
				release := e.slow.hold()
				results := make(chan error, replies)
				for range replies {
					go func() { results <- e.read(1 << 20) }()
				}
				synctest.Wait()
				release()
				for range replies {
					if err := <-results; err != nil {
						t.Errorf("a reply did not arrive: %v", err)
					}
				}
				e.healthy()
			})
		})
	}
}

func TestRepliesNobodyReadsLeaveTheTunnelToTheOthers(t *testing.T) {
	inTunnel(t, func(e *windowEnv) {
		for range 8 {
			resp, err := e.ask(8 << 20)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
		}
		synctest.Wait()
		e.healthy()
		if err := e.read(1 << 20); err != nil {
			t.Fatalf("a reply beside unread ones did not arrive: %v", err)
		}
	})
}

func TestTheTunnelWindowLeavesRoomInTheQueue(t *testing.T) {
	const replyHeaders, updatesOfAnUpload = 512, 2 * (1 << 20) / (4 << 10) * 13
	overhead := (tunnelWindow/(16<<10)+nodeMaxStreams)*h2HeaderLen + nodeMaxStreams*replyHeaders + updatesOfAnUpload
	if tunnelWindow+overhead > linkInboxLimit {
		t.Fatalf("a window of %d and %d bytes of other frames overflow the queue of %d", tunnelWindow, overhead, linkInboxLimit)
	}
}

func h2Frame(kind byte, stream uint32, payload []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(int64(len(payload))<<8&math.MaxUint32)|uint32(kind))
	return append(binary.BigEndian.AppendUint32(append(b, 0), stream), payload...)
}

func h2Update(stream, n uint32) []byte {
	return h2Frame(h2WindowUpdate, stream, binary.BigEndian.AppendUint32(nil, n))
}

type scriptConn struct {
	net.Conn
	in  *bytes.Reader
	out bytes.Buffer
}

func (c *scriptConn) Read(p []byte) (int, error)  { return c.in.Read(p) }
func (c *scriptConn) Write(p []byte) (int, error) { return c.out.Write(p) }

func TestTheWindowIsRewrittenHoweverTheBytesAreCut(t *testing.T) {
	settings := h2Frame(4, 0, make([]byte, 12))
	request := h2Frame(1, 1, bytes.Repeat([]byte{h2WindowUpdate}, 40))
	wire := slices.Concat([]byte(h2Preface), settings, h2Update(0, 1<<30), request, h2Update(0, 5000), h2Update(1, 7000))
	arriving := slices.Concat(h2Frame(1, 1, make([]byte, 30)), h2Frame(h2Data, 1, make([]byte, tunnelWindowReturn-1)), h2Frame(h2Data, 1, make([]byte, 1)))
	want := map[uint32]int{0: tunnelWindow - h2InitialWindow + tunnelWindowReturn, 1: 7000}
	for _, cut := range []int{1, 2, 3, 7, 9, 10, 13, 4096, len(wire)} {
		conn := &scriptConn{in: bytes.NewReader(arriving)}
		c := newWindowConn(conn)
		for part := range slices.Chunk(wire, cut) {
			if n, err := c.Write(part); n != len(part) || err != nil {
				t.Fatalf("cut %d: wrote %d, %v", cut, n, err)
			}
		}
		if _, err := io.CopyBuffer(io.Discard, struct{ io.Reader }{c}, make([]byte, cut)); err != nil {
			t.Fatal(err)
		}
		out, found := bytes.CutPrefix(conn.out.Bytes(), []byte(h2Preface))
		if !found {
			t.Fatalf("cut %d: the preface changed", cut)
		}
		granted := map[uint32]int{}
		var rest []byte
		for len(out) > 0 {
			size := h2HeaderLen + int(out[1])<<8 + int(out[2])
			frame := out[:size]
			out = out[size:]
			if frame[3] == h2WindowUpdate {
				granted[binary.BigEndian.Uint32(frame[5:9])] += int(binary.BigEndian.Uint32(frame[9:]))
				continue
			}
			rest = append(rest, frame...)
		}
		if granted[0] != want[0] || granted[1] != want[1] {
			t.Errorf("cut %d: granted %v, want %v", cut, granted, want)
		}
		if !bytes.Equal(rest, slices.Concat(settings, request)) {
			t.Errorf("cut %d: another frame changed", cut)
		}
	}
}

func TestTheServerOffersANodeTheTunnelWindow(t *testing.T) {
	e := newTunnelEnv(t)
	ws, err := e.dial(e.node.Credential, e.ticket(e.node.Credential))
	if err != nil {
		t.Fatal(err)
	}
	conn := newTunnelConn(ws)
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, make([]byte, len(h2Preface))); err != nil {
		t.Fatal(err)
	}
	for {
		var head [h2HeaderLen]byte
		if _, err := io.ReadFull(conn, head[:]); err != nil {
			t.Fatal(err)
		}
		payload := make([]byte, int(head[1])<<8|int(head[2]))
		if _, err := io.ReadFull(conn, payload); err != nil {
			t.Fatal(err)
		}
		if head[3] != h2WindowUpdate {
			continue
		}
		if got := int(binary.BigEndian.Uint32(payload)) + h2InitialWindow; got != tunnelWindow {
			t.Fatalf("the window is %d, want %d", got, tunnelWindow)
		}
		return
	}
}
