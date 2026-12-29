package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/nodes/update"
)

const (
	first  = "v0.0.1"
	second = "v0.0.2"
	broken = "v0.0.3"
	onQuit = "v0.0.4"
	atOpen = "v0.0.5"
	within = 3 * time.Minute
)

type options struct {
	kind, packages, app, target, nodeProgram, data, updates, node string
}

func main() {
	var o options
	flag.StringVar(&o.kind, "kind", "", "appimage, setup or dmg")
	flag.StringVar(&o.packages, "packages", "", "the directory with the three versions' packages")
	flag.StringVar(&o.app, "app", "", "the installed app's program")
	flag.StringVar(&o.target, "target", "", "the file or folder an update replaces")
	flag.StringVar(&o.nodeProgram, "node-program", "", "the installed node, which must change with the app")
	flag.StringVar(&o.data, "data", "", "the app's settings folder")
	flag.StringVar(&o.updates, "updates", "", "the app's updates folder (updates in the settings folder by default)")
	flag.StringVar(&o.node, "node", "", "the node's state folder")
	flag.Parse()
	if o.updates == "" {
		o.updates = filepath.Join(o.data, "updates")
	}
	if err := check(o); err != nil {
		fmt.Fprintln(os.Stderr, "updatecheck:", err)
		for _, name := range []string{"update.log", "app.log", "journal.json", "refused.json"} {
			if data, err := os.ReadFile(filepath.Join(o.updates, name)); err == nil {
				fmt.Fprintf(os.Stderr, "--- %s\n%s\n", name, data)
			}
		}
		os.Exit(1)
	}
}

type release struct {
	mu       sync.Mutex
	files    map[string][]byte
	fetched  map[string]int
	packages string
	key      ed25519.PrivateKey
	pkg      update.AppPackage
}

func (r *release) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	data, found := r.files[req.URL.Path]
	r.fetched[req.URL.Path]++
	r.mu.Unlock()
	if !found {
		http.NotFound(w, req)
		return
	}
	_, _ = w.Write(data)
}

func (r *release) publish(version string, corrupt bool) error {
	root, err := os.OpenRoot(r.packages)
	if err != nil {
		return err
	}
	defer root.Close()
	raw, signature, _, err := update.PackApp(r.key, version, root, []update.AppPackage{r.pkg}, time.Now())
	if err != nil {
		return err
	}
	name := r.pkg.Name(version)
	data, err := root.ReadFile(name)
	if err != nil {
		return err
	}
	if corrupt {
		data[len(data)/2] ^= 1
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files = map[string][]byte{
		"/releases/latest/download/" + update.AppManifestName:  raw,
		"/releases/latest/download/" + update.AppSignatureName: signature,
		"/releases/download/" + version + "/" + name:           data,
	}
	return nil
}

func (r *release) downloads(version string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fetched["/releases/download/"+version+"/"+r.pkg.Name(version)]
}

func certificate() (tls.Certificate, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	about := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "updatecheck"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, about, about, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

func check(o options) error {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	pair, trusted, err := certificate()
	if err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	source := &release{
		packages: o.packages, key: private, fetched: map[string]int{},
		pkg: update.AppPackage{Kind: update.AppKind(o.kind), Target: update.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}},
	}
	server := &http.Server{Handler: source, ReadHeaderTimeout: 10 * time.Second, TLSConfig: &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13}}
	go func() { _ = server.ServeTLS(listener, "", "") }()
	defer server.Close()

	kept, err := keep(o, "https://"+listener.Addr().String()+"/releases", trusted, public)
	if err != nil {
		return err
	}
	if err := says(o, first); err != nil {
		return err
	}
	step("a download that doesn't match its signed hash is refused")
	if err := source.publish(second, true); err != nil {
		return err
	}
	if err := open(o); err != nil {
		return err
	}
	if err := until("the app asked twice for the package", func() bool { return source.downloads(second) >= 2 }); err != nil {
		return err
	}
	if err := says(o, first); err != nil {
		return err
	}

	step(first + " updates itself to " + second)
	if err := source.publish(second, false); err != nil {
		return err
	}
	if err := until(second+" is in place and healthy", func() bool { return says(o, second) == nil && settled(o) }); err != nil {
		return err
	}
	if log, err := os.ReadFile(filepath.Join(o.updates, "update.log")); err != nil || !strings.Contains(string(log), second+" runs in place of "+first) {
		return fmt.Errorf("the helper's log doesn't say so: %s %w", log, err)
	}
	if err := kept.same(); err != nil {
		return err
	}

	step(second + " tries " + broken + ", which doesn't start, and goes back")
	if err := source.publish(broken, false); err != nil {
		return err
	}
	refused := ""
	if err := until(broken+" was refused", func() bool {
		data, _ := os.ReadFile(filepath.Join(o.updates, "refused.json"))
		refused = string(data)
		return refused != "" && settled(o)
	}); err != nil {
		return err
	}
	if want := `{"version":"` + broken + `","reason":"not_healthy"}`; refused != want {
		return fmt.Errorf("the app recorded %s, want %s", refused, want)
	}
	if err := says(o, second); err != nil {
		return err
	}
	tries := source.downloads(broken)
	time.Sleep(12 * time.Second)
	if now := source.downloads(broken); tries != 1 || now != tries {
		return fmt.Errorf("the broken version was downloaded %d times, then %d", tries, now)
	}
	if err := says(o, second); err != nil {
		return err
	}
	if err := kept.same(); err != nil {
		return err
	}
	return whileThePersonUsesIt(o, source, kept)
}

func whileThePersonUsesIt(o options, source *release, kept keptFiles) error {
	step("Quit ends the app and leaves it ended")
	if err := errors.Join(quit(o), kept.patient(o)); err != nil {
		return err
	}
	step("an update that is ready is installed when the person quits, and the app stays ended")
	if err := source.publish(onQuit, false); err != nil {
		return err
	}
	if err := errors.Join(open(o), ready(o, onQuit, source)); err != nil {
		return err
	}
	if err := says(o, second); err != nil {
		return err
	}
	if err := quit(o); err != nil {
		return err
	}
	if err := until(onQuit+" waits for its first start", func() bool { return phase(o) == "installed" }); err != nil {
		return err
	}
	time.Sleep(5 * time.Second)
	if running(o) != 0 {
		return errors.New("the app opened again by itself")
	}
	if err := says(o, onQuit); err != nil {
		return err
	}
	if err := errors.Join(open(o), until(onQuit+" runs and is healthy", func() bool { return running(o) != 0 && settled(o) })); err != nil {
		return err
	}

	step("an update that is ready when the app is killed is installed at the next start")
	if err := source.publish(atOpen, false); err != nil {
		return err
	}
	if err := ready(o, atOpen, source); err != nil {
		return err
	}
	if err := kill(o); err != nil {
		return err
	}
	if err := says(o, onQuit); err != nil {
		return err
	}
	if err := open(o); err != nil {
		return err
	}
	if err := until(atOpen+" is in place, runs and is healthy", func() bool { return running(o) != 0 && settled(o) && says(o, atOpen) == nil }); err != nil {
		return err
	}
	return kept.same()
}

func open(o options) error {
	app := exec.CommandContext(context.Background(), o.app)
	app.Stdout, app.Stderr = os.Stdout, os.Stderr
	if err := app.Start(); err != nil {
		return err
	}
	go func() { _ = app.Wait() }()
	return nil
}

func running(o options) int {
	lock, err := lockfile.Lock(filepath.Join(o.data, "update-test-alive"))
	if err == nil {
		_ = lock.Close()
		return 0
	}
	if held, ok := errors.AsType[*lockfile.HeldError](err); ok && held.PID > 0 {
		return held.PID
	}
	return -1
}

func quit(o options) error {
	if err := until("the app runs", func() bool { return running(o) != 0 }); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(o.data, "update-test-quit"), nil, 0o600); err != nil {
		return err
	}
	return until("the app ended", func() bool { return running(o) == 0 })
}

func kill(o options) error {
	pid := running(o)
	if pid <= 0 {
		return fmt.Errorf("the app's process is not known: %d", pid)
	}
	app, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := app.Kill(); err != nil {
		return err
	}
	return until("the app was killed", func() bool { return running(o) == 0 })
}

func ready(o options, version string, source *release) error {
	return until(version+" is ready and waits", func() bool {
		_, err := os.Stat(filepath.Join(o.updates, "ready.json"))
		return err == nil && source.downloads(version) == 1 && running(o) != 0
	})
}

func phase(o options) string {
	var journal struct {
		Phase string `json:"phase"`
	}
	data, err := os.ReadFile(filepath.Join(o.updates, "journal.json"))
	if err != nil || json.Unmarshal(data, &journal) != nil {
		return ""
	}
	return journal.Phase
}

func step(text string) { fmt.Println("==", text) }

func until(what string, holds func() bool) error {
	for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if holds() {
			fmt.Println(what)
			return nil
		}
	}
	return fmt.Errorf("in %s it never happened: %s", within, what)
}

func settled(o options) bool {
	_, err := os.Stat(filepath.Join(o.updates, "journal.json"))
	return errors.Is(err, fs.ErrNotExist)
}

func says(o options, version string) error {
	for _, program := range []string{o.app, o.nodeProgram} {
		if program == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, err := exec.CommandContext(ctx, program, "--version").Output()
		cancel()
		if err != nil || strings.TrimSpace(string(out)) != version {
			return fmt.Errorf("%s says %q (%w), want %s", program, out, err, version)
		}
	}
	return nil
}

type keptFiles map[string][32]byte

func keep(o options, base string, trusted, public []byte) (keptFiles, error) {
	test, err := json.Marshal(map[string]any{"base": base, "certificate": trusted, "key": public, "hide": true})
	if err != nil {
		return nil, err
	}
	kept := keptFiles{}
	for path, data := range map[string][]byte{
		filepath.Join(o.data, "update-test.json"):        test,
		filepath.Join(o.data, "settings.json"):           []byte(`{"server":"https://taskto.invalid"}`),
		filepath.Join(o.data, "window", "kept-cookies"):  []byte("cookies"),
		filepath.Join(o.node, "kept-credential"):         []byte("pairing"),
		filepath.Join(o.node, "kept-node-settings.json"): []byte(`{"paused":true}`),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, err
		}
		kept[path] = sha256.Sum256(data)
	}
	return kept, nil
}

func (k keptFiles) patient(o options) error {
	path := filepath.Join(o.data, "update-test.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	test := map[string]any{}
	if err := json.Unmarshal(data, &test); err != nil {
		return err
	}
	test["patient"] = true
	if data, err = json.Marshal(test); err != nil {
		return err
	}
	k[path] = sha256.Sum256(data)
	return os.WriteFile(path, data, 0o600)
}

func (k keptFiles) same() error {
	for path, sum := range k {
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		now := sha256.New()
		_, err = io.Copy(now, file)
		_ = file.Close()
		if err != nil || !bytes.Equal(now.Sum(nil), sum[:]) {
			return fmt.Errorf("the update changed %s (%w)", path, err)
		}
	}
	return nil
}
