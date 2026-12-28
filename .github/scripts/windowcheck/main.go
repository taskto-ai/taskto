package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

const code = "AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA"

const page = `<!doctype html><title>check</title><style>html{background:#00a040}a{position:fixed;inset:0}iframe{border:0;width:1px;height:1px}</style><a></a><script>
const link = document.querySelector("a")
link.href = "taskto://pair?" + new URLSearchParams({ server: location.origin, code: "` + code + `" })
for (const word of ["this_computer", "sign_in", "pair " + link.href]) {
  console.log(word)
  for (const name of ["external", "taskto", word]) try { window.webkit.messageHandlers[name].postMessage(word) } catch {}
  try { window.chrome.webview.postMessage(word) } catch {}
}
link.focus()
link.click()
link.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }))
open(link.href)
for (const target of ["_self", "_top"]) {
  const frame = document.body.appendChild(document.createElement("iframe"))
  const inner = frame.contentDocument.body.appendChild(frame.contentDocument.createElement("a"))
  inner.href = link.href
  inner.target = target
  inner.click()
}
document.body.appendChild(document.createElement("iframe")).src = link.href
setTimeout(() => { location.href = link.href }, 500)
setTimeout(() => { location.href = "/sent-on" }, 1000)
setTimeout(() => fetch("/ran", { method: "POST" }), 1500)
let ready = 0
const attempt = (go) => {
  link.focus()
  if (link.matches(":hover, :focus")) ready++
  go()
}
const follow = () => attempt(() => link.click())
const goThere = () => attempt(() => { location.href = link.href })
new MutationObserver((_, told) => {
  told.disconnect()
  follow()
  queueMicrotask(goThere)
  for (const wait of [0, 30, 200, 600, 1200]) {
    setTimeout(follow, wait)
    setTimeout(goThere, wait + 15)
  }
  setTimeout(report, 2500)
}).observe(document.documentElement, { attributes: true })
const report = () => {
  const value = document.documentElement.getAttribute("data-taskto-computer")
  const framed = [...document.querySelectorAll("iframe")].some((frame) => frame.contentDocument?.documentElement.hasAttribute("data-taskto-computer"))
  const before = sessionStorage.getItem("before")
  sessionStorage.setItem("before", ready > 0)
  if (before !== null) fetch("/computer?" + new URLSearchParams({ value, framed, before, after: ready > 0 }), { method: "POST" })
  else location.reload()
}</script>`

const pressPage = `<!doctype html><title>check</title><style>*{position:fixed;inset:0;margin:0;border:0;width:100vw;height:100vh}</style><body><script>
const asked = "%s"
const kind = asked.replace("_focused", "")
const address = "taskto://pair?" + new URLSearchParams({ server: location.origin, code: "` + code + `" })
const framed = kind.startsWith("frame")
const place = framed ? document.body.appendChild(document.createElement("iframe")).contentDocument : document
const link = place.body.appendChild(place.createElement(kind === "script" ? "div" : "a"))
link.style = "position:fixed;inset:0"
if (kind === "script") link.onclick = () => { location.href = address }
else link.href = { redirect: "/sent-on", folders: "taskto://folders" }[kind] ?? address
if (kind === "frame_top") link.target = "_top"
if (asked !== kind) {
  const focused = document.body.appendChild(document.createElement("a"))
  focused.href = address
  focused.style = "width:1px;height:1px"
  link.addEventListener("click", () => focused.focus(), { capture: true })
}
link.addEventListener("click", () => fetch("/pressed", { method: "POST", keepalive: true }))
fetch("/ran", { method: "POST" })</script>`

const seenScript = `<script>
for (const kind of ["pointermove", "pointerdown", "pointerup", "click", "focus", "blur", "visibilitychange"]) {
  let told = 0
  addEventListener(kind, (event) => {
    if (!event.isTrusted || told++ > 4) return
    const link = document.querySelector("a")
    const seen = { kind, on: event.target.nodeName ?? "window", hover: link.matches(":hover"), focus: link.matches(":focus"), front: document.hasFocus(), shown: document.visibilityState }
    fetch("/seen?" + new URLSearchParams(seen), { method: "POST", keepalive: true })
  }, { capture: true })
}</script>`

var presses = []string{"link", "folders", "frame", "frame_top", "redirect", "script", "redirect_focused", "script_focused"}

func servesPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/sent-on" {
		w.Header().Set("Location", "taskto://pair?"+url.Values{"server": {"http://" + r.Host}, "code": {code}}.Encode())
		w.WriteHeader(http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	_, _ = io.WriteString(w, page)
}

func main() {
	app := flag.String("app", "", "the taskto-desktop program")
	version := flag.String("version", "", "check only that this program prints this version")
	panel := flag.Bool("panel", false, "check only that the app starts, that its built panel shows this computer, and that it stays up")
	refused := flag.Bool("refused", false, "the window must not open")
	during := flag.String("during", "", "a program to run while the window is open")
	press := flag.String("press", "", "what the program of -during presses in the page, one of "+strings.Join(presses, ", ")+": the window passes a pairing link to the app only for a link of the page itself")
	files := flag.String("files", "", "what the program of -during does with a file, one of "+filesKindNames()+": the page gets it only when it is dropped or pasted from another program. The program gets the kind and the file's path")
	serve := flag.Bool("serve", false, "only serve the page, and print its address")
	stays := flag.Duration("stays", 8*time.Second, "how long the program must stay up")
	flag.Parse()
	var err error
	switch {
	case *serve:
		err = servePage()
	case *version != "":
		err = checkVersion(*app, *version)
	case *files != "":
		err = checkFiles(*app, *files, *during)
	case *panel:
		err = checkPanel(*app, *during, *stays)
	default:
		err = checkWindow(*app, *refused, *press, *during, *stays)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "windowcheck:", err)
		os.Exit(1)
	}
}

const triesOver = "the page is done following its link by itself"

func servePage() error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	fmt.Println("http://" + listener.Addr().String())
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(servesSeenPage)}
	return server.Serve(listener)
}

func servesSeenPage(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == "/seen" {
		fmt.Println(time.Now().UTC().Format("15:04:05.000"), "the page saw", r.URL.RawQuery)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/computer" {
		fmt.Println(time.Now().UTC().Format("15:04:05.000"), triesOver)
		return
	}
	if r.URL.Path != "/" {
		servesPage(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	_, _ = io.WriteString(w, strings.Replace(page, "<script>", seenScript+"<script>", 1))
}

func checkVersion(app, want string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, app, "-version").CombinedOutput()
	if err != nil || string(out) != want+"\n" {
		return fmt.Errorf("%s says its version is %q (%v), want %q", app, out, err, want)
	}
	fmt.Println("version:", want)
	return nil
}

type program struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	spoken *strings.Builder
	ended  chan error
}

func start(output io.Writer, app string, args ...string) (*program, error) {
	cmd := exec.Command(app, args...)
	spoken := &strings.Builder{}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = spoken, output, 2*time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &program{cmd: cmd, stdin: stdin, spoken: spoken, ended: make(chan error, 1)}
	go func() { p.ended <- cmd.Wait() }()
	return p, nil
}

func (p *program) kill() { _ = p.cmd.Process.Kill() }

const panelShows = "the panel shows this computer"

type listener struct {
	text  []byte
	found chan struct{}
}

func (l *listener) Write(p []byte) (int, error) {
	if l.found != nil {
		l.text = append(l.text, p...)
		if bytes.Contains(l.text, []byte(panelShows)) {
			close(l.found)
			l.found = nil
		}
	}
	return os.Stderr.Write(p)
}

func checkPanel(app, during string, stays time.Duration) error {
	shown := make(chan struct{})
	p, err := start(&listener{found: shown}, app)
	if err != nil {
		return err
	}
	defer p.kill()
	select {
	case <-shown:
	case err := <-p.ended:
		return fmt.Errorf("the app ended by itself: %v", err)
	case <-time.After(45 * time.Second):
		return fmt.Errorf("the panel did not show this computer in 45 seconds: it is blank, broken or the placeholder")
	}
	if err := runDuring(during); err != nil {
		return err
	}
	select {
	case err := <-p.ended:
		return fmt.Errorf("the app ended by itself: %v", err)
	case <-time.After(stays):
		fmt.Println("the app's panel showed this computer, and the app stayed up for", stays)
		return nil
	}
}

func runDuring(during string, args ...string) error {
	if during == "" {
		return nil
	}
	cmd := exec.Command(during, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", during, err)
	}
	return nil
}

func checkComputer(p *program, computer <-chan string) error {
	if _, err := io.WriteString(p.stdin, "computer 12\n"); err != nil {
		return err
	}
	select {
	case got := <-computer:
		if got != "value=12&framed=false&before=true&after=true" {
			return fmt.Errorf("the page says %q, want computer 12 in no frame, and its link focused or under the pointer both before and after the reload: without that its tries prove nothing", got)
		}
		fmt.Println("the page was told its computer, also after a reload, its frames were not, and it tried to follow its link each time")
		return nil
	case err := <-p.ended:
		return fmt.Errorf("the window ended by itself: %v", err)
	case <-time.After(30 * time.Second):
		return fmt.Errorf("the page was not told its computer in 30 seconds")
	}
}

func checkWindow(app string, refused bool, press, during string, stays time.Duration) error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	computer := make(chan string, 100)
	asked, ran, pressed := make(chan struct{}, 100), make(chan struct{}, 100), make(chan struct{}, 100)
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/ran" {
			ran <- struct{}{}
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/computer" {
			computer <- r.URL.RawQuery
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/pressed" {
			pressed <- struct{}{}
			return
		}
		if r.URL.Path == "/api/login/methods" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"password":true,"sso":[],"desktop_sign_in":true}`)
			return
		}
		asked <- struct{}{}
		if press != "" && r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, pressPage, press)
			return
		}
		servesPage(w, r)
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	p, err := start(os.Stderr, app, "-window", "http://"+listener.Addr().String())
	if err != nil {
		return err
	}
	defer p.kill()
	if refused {
		select {
		case <-asked:
			return fmt.Errorf("the window opened, and it had to refuse")
		case <-time.After(stays):
			fmt.Println("the window refused to open")
			return nil
		}
	}
	select {
	case <-ran:
		fmt.Println("the window opened and its page ran")
	case err := <-p.ended:
		return fmt.Errorf("the window ended by itself: %v", err)
	case <-time.After(45 * time.Second):
		return fmt.Errorf("the window's page did not run in 45 seconds")
	}
	if err := runDuring(during); err != nil {
		return err
	}
	if press == "" {
		if err := checkComputer(p, computer); err != nil {
			return err
		}
	}
	select {
	case err := <-p.ended:
		return fmt.Errorf("the window ended by itself: %v", err)
	case <-time.After(stays):
	}
	_ = p.stdin.Close()
	select {
	case err := <-p.ended:
		if err != nil {
			return fmt.Errorf("the window ended with %v when the app went", err)
		}
		want := ""
		if press != "" && len(pressed) != 1 {
			return fmt.Errorf("the page was pressed %d times, want once", len(pressed))
		}
		if press == "link" {
			want = "pair taskto://pair?" + url.Values{"server": {"http://" + listener.Addr().String()}, "code": {code}}.Encode() + "\n"
		}
		if press == "folders" {
			want = "folders\n"
		}
		if said := p.spoken.String(); said != want {
			return fmt.Errorf("the window told the app %q, want %q", said, want)
		}
		fmt.Printf("the window ended when its pipe closed, and told the app %q\n", want)
		return nil
	case <-time.After(15 * time.Second):
		return fmt.Errorf("the window outlived the app")
	}
}
