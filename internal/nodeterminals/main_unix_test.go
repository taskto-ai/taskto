//go:build linux || darwin

package nodeterminals

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/shellterm"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == shellterm.HelperArg {
		os.Exit(shellterm.RunHelper())
	}
	if len(os.Args) > 2 && os.Args[1] == "node" && os.Args[2] == "login" {
		fmt.Printf("%q one more question? ", os.Args[3:])
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Println("answered")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const (
	person   = 7
	identity = "0123456789abcdef0123456789abcdef"
	shared   = "00112233445566aa"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type rig struct {
	t         *testing.T
	terminals *Terminals
	server    *httptest.Server
	clock     *clock
	home      string
	folder    string
	on        atomic.Bool
	broken    atomic.Bool
	opens     atomic.Int32
	onOpen    func()
	close     func()
}

func newRig(t *testing.T, change func(*Config)) *rig {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, clock: &clock{now: time.Now()}, home: home, folder: filepath.Join(home, "work")}
	if err := os.Mkdir(r.folder, 0o700); err != nil {
		t.Fatal(err)
	}
	r.on.Store(true)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	account := shellterm.Account{Name: "person", Home: home, Shell: "/bin/sh"}
	engine, err := shellterm.New(shellterm.Config{Exe: exe, Account: account, Path: "/usr/bin:/bin", Lang: "C.UTF-8", TempDir: "/tmp", Now: r.clock.Now, Check: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Account: cliowner.Account{User: person, Identity: identity}, Engine: engine,
		On: func() (bool, error) {
			if r.broken.Load() {
				return true, io.ErrUnexpectedEOF
			}
			return r.on.Load(), nil
		},
		Open: func(name string) (*shellterm.Folder, error) {
			r.opens.Add(1)
			if r.onOpen != nil {
				r.onOpen()
			}
			if name == Home {
				return shellterm.OpenHome(account)
			}
			return shellterm.OpenFolder(r.folder, func(*os.Root) error { return nil })
		},
		Now: r.clock.Now, Check: 10 * time.Millisecond, Wait: 200 * time.Millisecond,
	}
	if change != nil {
		change(&cfg)
	}
	if r.terminals, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	r.close = sync.OnceFunc(r.terminals.Close)
	r.server = httptest.NewServer(r.terminals.Handler())
	t.Cleanup(func() {
		r.server.CloseClientConnections()
		r.close()
		r.server.Close()
	})
	return r
}

type reply struct {
	status int
	body   string
	start  int64
	Refusal
}

func (r *rig) do(method, path, body string) reply { return r.as(identity, method, path, body) }

func (r *rig) as(who, method, path, body string) reply {
	r.t.Helper()
	req, err := http.NewRequestWithContext(r.t.Context(), method, r.server.URL+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	if who != "" {
		req.Header.Set(IdentityHeader, who)
	}
	resp, err := r.server.Client().Do(req)
	if err != nil {
		r.t.Error(err)
		return reply{}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Error(err)
	}
	out := reply{status: resp.StatusCode, body: string(data)}
	out.start, _ = strconv.ParseInt(resp.Header.Get(StartHeader), 10, 64)
	if resp.StatusCode >= 400 {
		_ = json.Unmarshal(data, &out.Refusal)
	}
	return out
}

const openHome = `{"user":7,"kind":"shell","folder":"home","cols":90,"rows":30}`

func (r *rig) open() string {
	r.t.Helper()
	got := r.do("POST", "/terminals", openHome)
	var opened OpenReply
	if got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &opened) != nil || len(opened.ID) != 32 {
		r.t.Fatalf("open: %d %s", got.status, got.body)
	}
	return opened.ID
}

func (r *rig) list() List {
	r.t.Helper()
	got := r.do("GET", "/terminals?user=7", "")
	var list List
	if got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &list) != nil {
		r.t.Fatalf("list: %d %s", got.status, got.body)
	}
	return list
}

func (r *rig) typed(id string, seq int, text string) reply {
	r.t.Helper()
	return r.do("POST", fmt.Sprintf("/terminals/%s/input?user=7&seq=%d", id, seq), text)
}

func (r *rig) output(id string, after int64) reply {
	r.t.Helper()
	return r.do("GET", fmt.Sprintf("/terminals/%s/output?user=7&after=%d", id, after), "")
}

func (r *rig) until(id, want string) (seen string, after int64) {
	r.t.Helper()
	var out bytes.Buffer
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		got := r.output(id, after)
		if got.status != http.StatusOK {
			r.t.Fatalf("waiting for %q after %q: %d %s", want, out.String(), got.status, got.body)
		}
		out.WriteString(got.body)
		after = got.start + int64(len(got.body))
		if strings.Contains(out.String(), want) {
			return out.String(), after
		}
	}
	r.t.Fatalf("never saw %q in %q", want, out.String())
	return "", 0
}

func (r *rig) endsFor(id string, want shellterm.Reason) {
	r.t.Helper()
	terminal, ok := r.terminals.cfg.Engine.Get(id)
	if !ok {
		r.t.Fatal("the terminal is not known")
	}
	select {
	case <-terminal.Done():
	case <-time.After(15 * time.Second):
		r.t.Fatalf("the terminal is still open, waiting for %q", want)
	}
	if got := terminal.Reason(); got != want {
		r.t.Fatalf("the terminal ended as %q, not %q", got, want)
	}
}

func (r *rig) staysOpen(id string) {
	r.t.Helper()
	time.Sleep(100 * time.Millisecond)
	terminal, ok := r.terminals.cfg.Engine.Get(id)
	if !ok {
		r.t.Fatal("the terminal is not known")
	}
	select {
	case <-terminal.Done():
		r.t.Fatalf("the terminal ended as %q", terminal.Reason())
	default:
	}
}
