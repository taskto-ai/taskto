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
	"sync/atomic"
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

func (b *inbox) held() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.size
}

func bigReplies() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/health", healthy())
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		_, _ = w.Write(make([]byte, size))
	})
	mux.HandleFunc("/take", func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, strconv.FormatInt(n, 10))
	})
	return mux
}

type computer struct {
	name      string
	announced []string
	queue     int
	window    int
	upload    int
}

func computers() []computer {
	return []computer{
		{"an old computer", nil, 256 << 10, 192 << 10, 192 << 10},
		{"a new computer", []string{strconv.Itoa(linkInboxLimit)}, linkInboxLimit, 1536 << 10, 1 << 20},
	}
}

type windowEnv struct {
	t         *testing.T
	cc        *http.ClientConn
	slow      *heldReader
	slowNode  *heldReader
	gateQueue *inbox
	nodeQueue *inbox
}

func inTunnel(t *testing.T, c computer, across func(conn net.Conn, waits bool) net.Conn, test func(e *windowEnv)) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		gateEnd, nodeEnd := net.Pipe()
		gateTunnelEnd, serverEnd := net.Pipe()
		limits := linkLimits{inbox: c.queue}
		var ends sync.WaitGroup

		link := newGateLink(gateEnd, time.Hour, limits)
		node := newNodeLink(nodeEnd, limits)
		ends.Go(func() { _ = link.readLoop(ctx) })
		ends.Go(func() { _, _ = link.carry(ctx, across(gateTunnelEnd, true), time.Now) })
		if f, err := node.reader.next(); err != nil || f.kind != frameOpen {
			t.Fatalf("the gate opened no tunnel: %+v %v", f, err)
		}
		stream := newNodeStream(node, 1)
		node.stream, node.last = stream, 1
		slowNode := &heldReader{Conn: stream.conn}
		ends.Go(func() { _ = node.readLoop(nil, nil) })
		ends.Go(func() { _ = serveNodeLink(slowNode, bigReplies()) })

		slow := &heldReader{Conn: across(serverEnd, false)}
		cc, err := tunnelClient(ctx, slow, windowFor(c.announced))
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		gate, err := link.target(1)
		if err != nil || gate == nil {
			t.Fatalf("the gate has no tunnel: %v", err)
		}
		e := &windowEnv{t: t, cc: cc, slow: slow, slowNode: slowNode, gateQueue: gate.inbox, nodeQueue: stream.inbox}
		e.healthy()
		test(e)
		_ = cc.Close()
		_ = slow.Close()
		cancel()
		_ = gateEnd.Close()
		_ = nodeEnd.Close()
		stream.end(false)
		ends.Wait()
		<-stream.inbox.done
		synctest.Wait()
	})
}

func direct(conn net.Conn, _ bool) net.Conn { return conn }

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

func (e *windowEnv) upload(size int) error {
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPost, "http://node/take", bytes.NewReader(make([]byte, size)))
	if err != nil {
		return err
	}
	resp, err := e.cc.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err == nil && string(got) != strconv.Itoa(size) {
		err = errors.New("the computer took " + string(got) + " bytes")
	}
	return err
}

func (e *windowEnv) together(n int, one func() error, held func()) {
	e.t.Helper()
	results := make(chan error, n)
	for range n {
		go func() { results <- one() }()
	}
	synctest.Wait()
	held()
	for range n {
		if err := <-results; err != nil {
			e.t.Errorf("one of %d did not finish: %v", n, err)
		}
	}
	e.healthy()
}

func (e *windowEnv) queueHolds(q *inbox, window, limit int) {
	e.t.Helper()
	if got := q.held(); got < window-window/8 || got > limit {
		e.t.Errorf("the queue holds %d bytes, want about %d and never over %d", got, window, limit)
	}
}

func TestRepliesFasterThanTheUplinkKeepTheTunnel(t *testing.T) {
	for _, c := range computers() {
		for name, replies := range map[string]int{"one large reply": 1, "several at once": 8} {
			t.Run(c.name+", "+name, func(t *testing.T) {
				inTunnel(t, c, direct, func(e *windowEnv) {
					release := e.slow.hold()
					e.together(replies, func() error { return e.read(4 << 20) }, func() {
						e.queueHolds(e.gateQueue, c.window, c.queue)
						release()
					})
				})
			})
		}
	}
}

func TestUploadsFasterThanTheComputerKeepTheTunnel(t *testing.T) {
	for _, c := range computers() {
		for name, uploads := range map[string]int{"one large upload": 1, "eight at once": 8} {
			t.Run(c.name+", "+name, func(t *testing.T) {
				inTunnel(t, c, direct, func(e *windowEnv) {
					release := e.slowNode.hold()
					e.together(uploads, func() error { return e.upload(4 << 20) }, func() {
						e.queueHolds(e.nodeQueue, c.upload, c.queue)
						release()
					})
					for range 4 {
						if err := e.upload(1 << 20); err != nil {
							t.Fatalf("a later upload: %v", err)
						}
					}
				})
			})
		}
	}
}

func TestRepliesNobodyReadsLeaveTheTunnelToTheOthers(t *testing.T) {
	for _, c := range computers() {
		t.Run(c.name, func(t *testing.T) {
			inTunnel(t, c, direct, func(e *windowEnv) {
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
		})
	}
}

func TestTheWindowsLeaveRoomInTheQueues(t *testing.T) {
	const headers, updates = 512, 2 * (serverQueueLimit) / (4 << 10) * 13
	room := func(window, queue int) {
		t.Helper()
		otherWay := updates
		if queue == quietQueue {
			otherWay = 2 * (1 << 20) / (4 << 10) * 13
		}
		overhead := (window/(16<<10)+nodeMaxStreams)*h2HeaderLen + nodeMaxStreams*headers + otherWay
		if window+overhead > queue {
			t.Errorf("a window of %d and %d bytes of other frames overflow a queue of %d", window, overhead, queue)
		}
	}
	room(windowFor(nil), quietQueue)
	room(windowFor([]string{strconv.Itoa(linkInboxLimit)}), linkInboxLimit)
	room(nodeUploadWindow, linkInboxLimit)
}

func TestAComputersWordNeverTakesTheWindowPastTheServersLimit(t *testing.T) {
	const quiet, most = 192 << 10, 1536 << 10
	for name, c := range map[string]struct {
		announced []string
		want      int
	}{
		"nothing":           {nil, quiet},
		"empty":             {[]string{""}, quiet},
		"a word":            {[]string{"large"}, quiet},
		"a unit":            {[]string{"2MiB"}, quiet},
		"a sign":            {[]string{"+2097152"}, quiet},
		"a leading zero":    {[]string{"02097152"}, quiet},
		"a space":           {[]string{" 2097152"}, quiet},
		"a fraction":        {[]string{"2097152.0"}, quiet},
		"twice":             {[]string{"2097152", "2097152"}, quiet},
		"past any number":   {[]string{"99999999999999999999999999"}, quiet},
		"negative":          {[]string{"-2097152"}, quiet},
		"zero":              {[]string{"0"}, quiet},
		"tiny":              {[]string{"1"}, quiet},
		"under the old one": {[]string{"262143"}, quiet},
		"the old one":       {[]string{"262144"}, quiet},
		"between":           {[]string{"1048576"}, 768 << 10},
		"this version's":    {[]string{strconv.Itoa(linkInboxLimit)}, most},
		"larger":            {[]string{"2097153"}, most},
		"huge":              {[]string{"2147483647"}, most},
	} {
		if got := windowFor(c.announced); got != c.want {
			t.Errorf("%s: a window of %d, want %d", name, got, c.want)
		}
	}
}

func TestAnUndeliveredPieceStillCountsAgainstTheQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hold := make(chan struct{})
		var failed atomic.Bool
		b := startInbox(100, func([]byte) error { <-hold; return nil }, func() { failed.Store(true) })
		b.push(make([]byte, 60))
		synctest.Wait()
		if got := b.held(); got != 60 {
			t.Fatalf("the queue counts %d bytes while it delivers 60", got)
		}
		b.push(make([]byte, 60))
		close(hold)
		<-b.done
		if !failed.Load() {
			t.Fatal("the queue took more than its limit")
		}
	})
}

type distantConn struct {
	net.Conn
	waits  bool
	oneWay time.Duration
	rate   int
	free   time.Time
	queue  chan distantPiece
	end    chan struct{}
	once   sync.Once
}

type distantPiece struct {
	at time.Time
	b  []byte
}

func distant(oneWay time.Duration, bytesPerSecond int) func(net.Conn, bool) net.Conn {
	return func(conn net.Conn, waits bool) net.Conn {
		c := &distantConn{Conn: conn, waits: waits, oneWay: oneWay, rate: bytesPerSecond, queue: make(chan distantPiece, 1<<16), end: make(chan struct{})}
		go func() {
			for {
				select {
				case p := <-c.queue:
					select {
					case <-time.After(time.Until(p.at)):
					case <-c.end:
						return
					}
					if _, err := c.Conn.Write(p.b); err != nil {
						return
					}
				case <-c.end:
					return
				}
			}
		}()
		return c
	}
}

func (c *distantConn) SetWriteDeadline(time.Time) error { return nil }

func (c *distantConn) Write(p []byte) (int, error) {
	now := time.Now()
	if c.free.Before(now) {
		c.free = now
	}
	c.free = c.free.Add(time.Duration(len(p)) * time.Second / time.Duration(c.rate))
	if c.waits {
		time.Sleep(c.free.Sub(now))
	}
	select {
	case c.queue <- distantPiece{c.free.Add(c.oneWay), bytes.Clone(p)}:
		return len(p), nil
	case <-c.end:
		return 0, net.ErrClosed
	}
}

func (c *distantConn) Close() error {
	c.once.Do(func() { close(c.end) })
	return c.Conn.Close()
}

func TestANewComputerAnswersFasterOverADistantLink(t *testing.T) {
	took := map[string]time.Duration{}
	for _, c := range computers() {
		t.Run(c.name, func(t *testing.T) {
			inTunnel(t, c, distant(50*time.Millisecond, 100_000_000/8), func(e *windowEnv) {
				start := time.Now()
				if err := e.read(8 << 20); err != nil {
					t.Fatal(err)
				}
				took[c.name] = time.Since(start)
			})
		})
	}
	before, after := took["an old computer"], took["a new computer"]
	t.Logf("8 MiB at 100 Mbit/s and a round trip of 100 ms: %v with an old computer, %v with a new one", before, after)
	if after <= 0 || before < 4*after {
		t.Errorf("%v with an old computer, %v with a new one", before, after)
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

func readFrames(t *testing.T, b []byte) (granted map[uint32]int, rest []byte) {
	t.Helper()
	granted = map[uint32]int{}
	for len(b) > 0 {
		size := h2HeaderLen + int(b[1])<<8 + int(b[2])
		frame := b[:size]
		b = b[size:]
		if frame[3] == h2WindowUpdate {
			granted[binary.BigEndian.Uint32(frame[5:9])] += int(binary.BigEndian.Uint32(frame[9:]))
			continue
		}
		rest = append(rest, frame...)
	}
	return granted, rest
}

func TestTheWindowIsRewrittenHoweverTheBytesAreCut(t *testing.T) {
	const window = 192 << 10
	const due = window / 16
	settings := h2Frame(4, 0, make([]byte, 12))
	request := h2Frame(1, 1, bytes.Repeat([]byte{h2WindowUpdate}, 40))
	sent := h2Frame(h2Data, 1, make([]byte, 9000))
	wire := slices.Concat([]byte(h2Preface), settings, h2Update(0, 1<<30), request, h2Update(0, 5000), h2Update(1, 7000), sent)
	headers := h2Frame(1, 1, make([]byte, 30))
	data := slices.Concat(h2Frame(h2Data, 1, make([]byte, due-1)), h2Frame(h2Data, 1, make([]byte, 1)))
	arriving := slices.Concat(h2Update(0, 1<<20-h2InitialWindow), headers, h2Update(1, 600), h2Update(0, 4000), data, h2Update(0, 1<<30))
	for _, cut := range []int{1, 2, 3, 7, 9, 10, 13, 4096, len(wire)} {
		conn := &scriptConn{in: bytes.NewReader(arriving)}
		c := newWindowConn(conn, window)
		for part := range slices.Chunk(wire, cut) {
			if n, err := c.Write(part); n != len(part) || err != nil {
				t.Fatalf("cut %d: wrote %d, %v", cut, n, err)
			}
		}
		var in bytes.Buffer
		if _, err := io.CopyBuffer(struct{ io.Writer }{&in}, struct{ io.Reader }{c}, make([]byte, cut)); err != nil {
			t.Fatal(err)
		}
		out, found := bytes.CutPrefix(conn.out.Bytes(), []byte(h2Preface))
		if !found {
			t.Fatalf("cut %d: the preface changed", cut)
		}
		granted, rest := readFrames(t, out)
		if granted[0] != window-h2InitialWindow+due || granted[1] != 7000 {
			t.Errorf("cut %d: the computer was granted %v", cut, granted)
		}
		if !bytes.Equal(rest, slices.Concat(settings, request, sent)) {
			t.Errorf("cut %d: another frame to the computer changed", cut)
		}
		granted, rest = readFrames(t, in.Bytes())
		if granted[0] != window-h2InitialWindow+9000 || granted[1] != 600 {
			t.Errorf("cut %d: the server was granted %v", cut, granted)
		}
		if !bytes.Equal(rest, slices.Concat(headers, data)) {
			t.Errorf("cut %d: another frame from the computer changed", cut)
		}
	}
}

func offeredWindow(t *testing.T, conn net.Conn) int {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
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
		if head[3] == h2WindowUpdate {
			return int(binary.BigEndian.Uint32(payload)) + h2InitialWindow
		}
	}
}

func TestTheServerOffersANodeTheTunnelWindow(t *testing.T) {
	for name, c := range map[string]struct {
		headers []string
		want    int
	}{
		"a computer that says nothing": {nil, 192 << 10},
		"a computer with no sense":     {[]string{queueHeader, "a lot"}, 192 << 10},
		"a computer that says 1 GiB":   {[]string{queueHeader, "1073741824"}, 1536 << 10},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTunnelEnv(t)
			ws, err := e.dial(e.node.Credential, e.ticket(e.node.Credential), c.headers...)
			if err != nil {
				t.Fatal(err)
			}
			conn := newTunnelConn(ws)
			defer conn.Close()
			if got := offeredWindow(t, conn); got != c.want {
				t.Fatalf("the window is %d, want %d", got, c.want)
			}
		})
	}
}

func TestTheRealGateSaysItsQueueAndGetsTheLargerWindow(t *testing.T) {
	e := newTunnelEnv(t)
	conn, err := productionTunnelEndpoint().dial(t.Context(), e.gateRecord())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := offeredWindow(t, conn); got != 1536<<10 {
		t.Fatalf("the window is %d", got)
	}
	if got := newGateLink(conn, time.Hour, linkLimits{}).inbox; got != linkInboxLimit {
		t.Fatalf("the gate announces %d and keeps %d", linkInboxLimit, got)
	}
}
