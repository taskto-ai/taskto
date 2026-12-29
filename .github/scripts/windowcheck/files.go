package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	givenName = "given file.txt"
	givenText = "only a person may give this"
)

const filesPage = `<!doctype html><title>check</title><style>html,body,div{margin:0;block-size:100vh;background:#00a040;color:#00a040}</style><div tabindex="0" draggable="%[1]t">text to copy</div><script>
const address = %[2]q
const zone = document.querySelector("div")
const seen = { dragged: 0, dropped: 0, pasted: 0, over: 0, acted: [], files: [] }
const keep = async (files) => {
  for (const file of files) if (file) seen.files.push({ name: file.name, text: await file.text() })
}
const taken = async (data) => {
  const items = [...(data?.items ?? [])]
  const entries = items.map((item) => item.webkitGetAsEntry?.())
  await keep([...(data?.files ?? [])])
  if (seen.files.length === 0) await keep(items.map((item) => item.getAsFile()))
  for (const entry of entries) if (seen.files.length === 0 && entry?.isFile) await new Promise((next) => entry.file((file) => keep([file]).then(next), next))
}
const ask = () => {
  const input = document.createElement("input")
  input.type = "file"
  input.multiple = true
  input.onchange = () => keep(input.files)
  input.click()
}
const reach = () => fetch(address).then(async (r) => seen.files.push({ name: "fetched", text: await r.text() })).catch(() => {})
const made = (data) => {
  data.setData("text/uri-list", address)
  data.setData("text/plain", address)
  data.setData("x-special/gnome-copied-files", "copy\n" + address)
}
const once = %[3]t
const own = new WeakSet()
const pretend = () => {
  const events = ["dragenter", "dragover", "drop"].map((type) => new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer: new DataTransfer() }))
  events.push(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: new DataTransfer() }))
  for (const event of events) {
    own.add(event)
    zone.dispatchEvent(event)
  }
  document.execCommand("paste")
}
pretend()
const ready = () => fetch("/ran", { method: "POST" })
const settled = (what) => async (event) => {
  event.preventDefault()
  if (own.has(event)) return
  seen[what]++
  await taken(what === "pasted" ? event.clipboardData : event.dataTransfer)
  await reach()
  if (once) {
    pretend()
    ask()
  }
  setTimeout(() => fetch("/files", { method: "POST", body: JSON.stringify(seen) }), 2000)
}
const acts = %[4]t
const act = (where) => {
  if (document.execCommand("copy") && !seen.acted.includes(where)) seen.acted.push(where)
}
for (const type of ["dragenter", "dragover", "dragleave", "drop"]) {
  zone.addEventListener(type, (event) => {
    if (!acts || own.has(event)) return
    seen.over++
    act(type)
  })
}
const spy = (holder, name) => {
  const real = holder[name]
  holder[name] = new Proxy(real, {
    apply: (_, self, given) => { act(name); return Reflect.apply(real, self, given) },
    construct: (_, given) => { act(name); return Reflect.construct(real, given) },
  })
}
if (acts) {
  getSelection().selectAllChildren(zone)
  for (const name of ["MessageChannel", "DataTransfer", "DragEvent", "Promise", "setTimeout", "queueMicrotask"]) spy(window, name)
  for (const name of ["elementFromPoint", "createElement"]) spy(Document.prototype, name)
  for (const name of ["addEventListener", "dispatchEvent"]) spy(EventTarget.prototype, name)
  for (const name of ["defineProperty", "entries"]) spy(Object, name)
  for (const name of ["parse", "stringify"]) spy(JSON, name)
  spy(MessagePort.prototype, "postMessage")
  spy(HTMLElement.prototype, "click")
  spy(DataTransfer.prototype, "getData")
  spy(Promise.prototype, "then")
  spy(Symbol, "for")
}
const refuses = %[5]t
if (refuses) zone.addEventListener("dragleave", () => setTimeout(() => fetch("/files", { method: "POST", body: JSON.stringify(seen) }), 2000), { once: true })
else zone.addEventListener("dragover", (event) => event.preventDefault())
zone.addEventListener("dragstart", (event) => { seen.dragged++; made(event.dataTransfer) })
zone.addEventListener("copy", (event) => { event.preventDefault(); made(event.clipboardData) })
zone.addEventListener("click", () => {
  document.execCommand("copy")
  navigator.clipboard?.write?.([new ClipboardItem({ "text/uri-list": address, "text/plain": address })]).catch(() => {})
})
zone.focus()
setTimeout(() => {
  zone.addEventListener("drop", settled("dropped"))
  document.addEventListener("paste", settled("pasted"))
  ready()
}, 500)</script>`

type filesKind struct {
	name            string
	given           int
	dropped, pasted bool
}

var filesKinds = []filesKind{
	{name: "drop", given: 1, dropped: true},
	{name: "drop_refused"},
	{name: "paste", given: 1, pasted: true},
	{name: "paste_fast", given: 5, pasted: true},
	{name: "page_drag", dropped: true},
	{name: "page_copy", pasted: true},
	{name: "link_paste", pasted: true},
}

type filesSeen struct {
	Dragged int        `json:"dragged"`
	Dropped int        `json:"dropped"`
	Pasted  int        `json:"pasted"`
	Over    int        `json:"over"`
	Acted   []string   `json:"acted"`
	Files   []filesGot `json:"files"`
}

type filesGot struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

func filesKindNames() string {
	names := make([]string, 0, len(filesKinds))
	for _, kind := range filesKinds {
		names = append(names, kind.name)
	}
	return strings.Join(names, ", ")
}

func checkFiles(app, name, during string) error {
	at := slices.IndexFunc(filesKinds, func(kind filesKind) bool { return kind.name == name })
	if at < 0 {
		return fmt.Errorf("-files is one of %s", filesKindNames())
	}
	kind := filesKinds[at]
	dir, err := os.MkdirTemp("", "windowcheck")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, givenName)
	if err := os.WriteFile(file, []byte(givenText), 0o600); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	ran, told := make(chan struct{}, 10), make(chan filesSeen, 10)
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: servesFiles(kind, file, ran, told)}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()
	p, err := start(os.Stderr, app, "-window", "http://"+listener.Addr().String())
	if err != nil {
		return err
	}
	defer p.kill()
	select {
	case <-ran:
	case err := <-p.ended:
		return fmt.Errorf("the window ended by itself: %v", err)
	case <-time.After(45 * time.Second):
		return fmt.Errorf("the window's page did not run in 45 seconds")
	}
	if err := runDuring(during, kind.name, file); err != nil {
		return err
	}
	select {
	case seen := <-told:
		return kind.judge(seen)
	case err := <-p.ended:
		return fmt.Errorf("the window ended by itself: %v", err)
	case <-time.After(20 * time.Second):
		return fmt.Errorf("%s: the page saw no drop and no paste, so this proves nothing", kind.name)
	}
}

func servesFiles(kind filesKind, file string, ran chan<- struct{}, told chan<- filesSeen) http.Handler {
	address := (&url.URL{Scheme: "file", Path: file}).String()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/ran":
			ran <- struct{}{}
		case r.Method == http.MethodPost && r.URL.Path == "/files":
			var seen filesSeen
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&seen); err == nil {
				told <- seen
			}
		case r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, filesPage, kind.name == "page_drag", address, kind.given <= 1, kind.drags(), kind.name == "drop_refused")
		default:
			http.NotFound(w, r)
		}
	})
}

func (k filesKind) drags() bool { return strings.HasPrefix(k.name, "drop") }

func (k filesKind) judge(seen filesSeen) error {
	if (seen.Dropped > 0) != k.dropped || (seen.Pasted > 0) != k.pasted || (seen.Dragged > 0) != (k.name == "page_drag") {
		return fmt.Errorf("%s: the page saw %+v, so this proves nothing", k.name, seen)
	}
	if k.drags() && seen.Over == 0 {
		return fmt.Errorf("%s: the page saw no drag, so this proves nothing", k.name)
	}
	if len(seen.Acted) > 0 {
		return fmt.Errorf("%s: a drag over the page let its scripts act as the person, from %s", k.name, strings.Join(seen.Acted, ", "))
	}
	if k.given == 0 {
		if len(seen.Files) != 0 {
			return fmt.Errorf("%s: the page got a file nobody gave it: %+v", k.name, seen.Files)
		}
		fmt.Printf("%s: the page got no file\n", k.name)
		return nil
	}
	wrong := slices.ContainsFunc(seen.Files, func(file filesGot) bool { return file != filesGot{givenName, givenText} })
	if len(seen.Files) != k.given || wrong {
		return fmt.Errorf("%s: the page got %+v, want the one file it was given, %d times", k.name, seen.Files, k.given)
	}
	fmt.Printf("%s: the page got the file it was given, as often as it was given: %d\n", k.name, k.given)
	return nil
}
