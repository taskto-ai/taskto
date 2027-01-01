package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

type updatePhase string

const (
	phasePrepared   updatePhase = "prepared"
	phaseReplacing  updatePhase = "replacing"
	phaseInstalled  updatePhase = "installed"
	phaseReplaced   updatePhase = "replaced"
	phaseRolledBack updatePhase = "rolled_back"
	phaseStuck      updatePhase = "stuck"
)

type journal struct {
	ID        string         `json:"id"`
	Phase     updatePhase    `json:"phase"`
	Kind      update.AppKind `json:"kind"`
	Target    string         `json:"target"`
	From      string         `json:"from"`
	To        string         `json:"to"`
	SHA256    string         `json:"sha256"`
	ClientRan bool           `json:"client_ran"`
	Refused   bool           `json:"refused"`
	Hidden    bool           `json:"hidden"`
	Window    bool           `json:"window"`
	Quit      bool           `json:"quit"`
	AsStart   bool           `json:"as_start"`
	Starts    int            `json:"starts"`
	Reason    updateReason   `json:"reason"`
}

func (j journal) needsClient() bool { return j.ClientRan && !j.Refused }

func (j journal) forAStart() journal {
	j.AsStart, j.Hidden, j.Window = true, false, false
	if !j.needsClient() {
		j.ClientRan, j.Refused = true, true
	}
	return j
}

func (j journal) cutOff() updateReason {
	if j.Quit || j.Reason == reasonCutOff {
		return reasonCutOff
	}
	return reasonInterrupted
}

type refusedUpdate struct {
	Version string       `json:"version"`
	Reason  updateReason `json:"reason"`
}

type setback struct {
	Version string       `json:"version"`
	Reason  updateReason `json:"reason"`
	Tries   int          `json:"tries"`
	Bad     int          `json:"bad"`
	Again   time.Time    `json:"again"`
}

type updateFolder string

func updatesIn(data string) updateFolder {
	if runtime.GOOS == "windows" {
		if local, err := os.UserCacheDir(); err == nil {
			return updateFolder(filepath.Join(local, "taskto-desktop", "updates"))
		}
	}
	return updateFolder(filepath.Join(data, "updates"))
}

func (f updateFolder) path(name string) string { return filepath.Join(string(f), name) }

func (f updateFolder) lock() string     { return f.path("lock") }
func (f updateFolder) healthy() string  { return f.path("healthy") }
func (f updateFolder) previous() string { return f.path("previous") }

func (f updateFolder) helper() string {
	if runtime.GOOS == "windows" {
		return f.path("helper.exe")
	}
	return f.path("helper")
}

func packageName(kind update.AppKind) string {
	switch kind {
	case update.AppSetup:
		return "package.exe"
	case update.AppDmg:
		return "package.dmg"
	}
	return "package.AppImage"
}

func (f updateFolder) pack(kind update.AppKind) string { return f.path(packageName(kind)) }

func newUpdateID() string { return rand.Text() }

func (f updateFolder) load() (journal, bool) {
	var j journal
	data, err := os.ReadFile(f.path("journal.json"))
	if err != nil || json.Unmarshal(data, &j) != nil || j.ID == "" {
		return journal{}, false
	}
	return j, true
}

func (f updateFolder) save(j journal) error { return f.write("journal.json", j) }

func (f updateFolder) write(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return replaceFile(f.path(name), data)
}

func replaceFile(path string, data []byte) error {
	temp := path + ".new"
	file, err := os.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	err = errors.Join(err, file.Sync(), file.Close())
	return takePlace(temp, path, err, renameFile)
}

func takePlace(temp, target string, written error, rename func(from, to string) error) error {
	err := written
	if err == nil {
		err = rename(temp, target)
	}
	if err != nil {
		_ = os.Remove(temp)
	}
	return err
}

func (f updateFolder) markHealthy(id string) error { return replaceFile(f.healthy(), []byte(id)) }

func (f updateFolder) isHealthy(id string) bool {
	data, err := os.ReadFile(f.healthy())
	return err == nil && string(data) == id
}

func (f updateFolder) read(name string, value any) {
	if data, err := os.ReadFile(f.path(name)); err == nil {
		_ = json.Unmarshal(data, value)
	}
}

func (f updateFolder) refused() (r refusedUpdate) {
	f.read("refused.json", &r)
	return r
}

func (f updateFolder) setback() (s setback) {
	f.read("setback.json", &s)
	return s
}

func (f updateFolder) refuse(version string, reason updateReason) error {
	return f.write("refused.json", refusedUpdate{version, reason})
}

func (f updateFolder) forget() {
	for _, name := range []string{"refused.json", "setback.json"} {
		_ = os.Remove(f.path(name))
	}
}

func (f updateFolder) end() { _ = os.Remove(f.path("journal.json")) }

func (f updateFolder) clear() {
	f.end()
	for _, name := range []string{"healthy", "previous", "room.json", readyFile, wantedFile, filepath.Base(f.helper()), packageName(update.AppImage), packageName(update.AppSetup), packageName(update.AppDmg)} {
		_ = os.RemoveAll(f.path(name))
	}
}

func copyFile(from, to string, mode os.FileMode) error {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	target, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(target, source)
	return errors.Join(err, target.Chmod(mode), target.Sync(), target.Close())
}

func putInPlace(from, target string, mode os.FileMode) error {
	temp := filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".taskto-new")
	return takePlace(temp, target, copyFile(from, temp, mode), renameFile)
}
