package clifiles_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type fakeUpload struct {
	conversation int64
	spec         cliworker.UploadSpec
	data         []byte
}

type uploadingWorker struct {
	*fakeWorker
	umu     sync.Mutex
	uploads map[string]*fakeUpload
	next    int
	calls   []string
	fault   func(op string, call int) (keep int, err error)
	lie     func(cliworker.FileState) cliworker.FileState
	flip    bool
	done    map[string]cliworker.FileState
	absent  error
}

func newUploadingWorker(fw *fakeWorker) *uploadingWorker {
	return &uploadingWorker{fakeWorker: fw, uploads: map[string]*fakeUpload{}}
}

func (u *uploadingWorker) called(op string) int {
	u.umu.Lock()
	defer u.umu.Unlock()
	n := 0
	for _, c := range u.calls {
		if c == op {
			n++
		}
	}
	return n
}

func (u *uploadingWorker) note(op string) (int, error) {
	u.calls = append(u.calls, op)
	if u.fault == nil {
		return 0, nil
	}
	return u.fault(op, len(u.calls))
}

func (u *uploadingWorker) UploadStart(_ context.Context, _ cliowner.Account, conversation int64, spec cliworker.UploadSpec) (cliworker.UploadState, error) {
	u.umu.Lock()
	defer u.umu.Unlock()
	if u.absent != nil {
		u.calls = append(u.calls, "start")
		return cliworker.UploadState{}, u.absent
	}
	if _, err := u.note("start"); err != nil {
		return cliworker.UploadState{}, err
	}
	for id, up := range u.uploads {
		if up.conversation == conversation && up.spec == spec {
			return cliworker.UploadState{ID: id, Offset: int64(len(up.data))}, nil
		}
	}
	u.next++
	id := fmt.Sprintf("%032x", u.next)
	u.uploads[id] = &fakeUpload{conversation: conversation, spec: spec}
	return cliworker.UploadState{ID: id}, nil
}

func (u *uploadingWorker) UploadAppend(_ context.Context, _ cliowner.Account, conversation int64, id string, offset, total int64, chunk []byte) (int64, error) {
	u.umu.Lock()
	defer u.umu.Unlock()
	keep, err := u.note("append")
	up, ok := u.uploads[id]
	if !ok || up.conversation != conversation {
		return 0, cliworker.ErrUploadMissing
	}
	if offset != int64(len(up.data)) {
		return 0, &cliworker.UploadOffsetError{Held: int64(len(up.data))}
	}
	if total != up.spec.Size {
		return 0, errors.New("another total")
	}
	if err != nil {
		up.data = append(up.data, chunk[:min(keep, len(chunk))]...)
		return 0, err
	}
	chunk = slices.Clone(chunk)
	if u.flip && len(chunk) > 0 {
		chunk[0] ^= 0xff
	}
	up.data = append(up.data, chunk...)
	return int64(len(up.data)), nil
}

func (u *uploadingWorker) UploadFinish(_ context.Context, a cliowner.Account, conversation int64, id string) (cliworker.FileState, error) {
	u.umu.Lock()
	defer u.umu.Unlock()
	_, err := u.note("finish")
	if again, ok := u.done[id]; ok {
		return again, nil
	}
	up, ok := u.uploads[id]
	if !ok || up.conversation != conversation {
		return cliworker.FileState{}, cliworker.ErrUploadMissing
	}
	if int64(len(up.data)) != up.spec.Size {
		return cliworker.FileState{}, &cliworker.UploadOffsetError{Held: int64(len(up.data))}
	}
	if sum(string(up.data)) != up.spec.SHA256 {
		delete(u.uploads, id)
		return cliworker.FileState{}, cliworker.ErrUploadHash
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.disk[conversation] == nil {
		if a.CopyAdopt {
			return cliworker.FileState{}, cliworker.ErrFilesMissing
		}
		u.disk[conversation] = map[string]*diskFile{}
	}
	if _, there := u.disk[conversation][up.spec.Path]; there {
		return cliworker.FileState{}, cliworker.ErrUploadExists
	}
	u.clock++
	u.disk[conversation][up.spec.Path] = &diskFile{body: string(up.data), mtime: u.clock}
	delete(u.uploads, id)
	done := cliworker.FileState{Path: up.spec.Path, Size: up.spec.Size, SHA256: up.spec.SHA256, MTime: u.clock}
	if u.done == nil {
		u.done = map[string]cliworker.FileState{}
	}
	u.done[id] = done
	if err != nil {
		return cliworker.FileState{}, err
	}
	if u.lie != nil {
		done = u.lie(done)
	}
	return done, nil
}

func uploadWorld(t *testing.T) (*nodeWorld, *uploadingWorker) {
	t.Helper()
	w := newNodeWorld(t, func(o *clifiles.Options) {
		o.UploadAbove = 50
		o.UploadPause = -1
	})
	up := newUploadingWorker(w.alice)
	w.nodes.nodes[aliceNode].worker = up
	return w, up
}

func bigBody(n int, seed string) string {
	return strings.Repeat(seed, n/len(seed)+1)[:n]
}

func TestANodeTurnSendsAFileOverTheThresholdByUploadAndTheRestInTheTar(t *testing.T) {
	w, up := uploadWorld(t)
	big := bigBody(400, "0123456789")
	w.put(w.world.alice, w.team, "big.md", big)
	w.put(w.world.alice, w.team, "small.md", "tiny")
	p := w.svc.Prepare(bg, w.onNode())
	if !p.Available || p.Summary.Unavailable != "" {
		t.Fatalf("prepared = %+v", p)
	}
	if got, _ := w.alice.read(w.conv, "Team/big.md"); got != big {
		t.Fatalf("the big file = %.20q", got)
	}
	if up.called("start") != 1 || up.called("finish") != 1 || up.called("append") == 0 {
		t.Fatalf("calls = %v", up.calls)
	}
	sm := w.alice.paths(w.conv)
	slices.Sort(sm)
	if !slices.Equal(sm, []string{"Team/big.md", "Team/small.md"}) {
		t.Fatalf("paths = %v", sm)
	}
	sum := w.svc.Finish(bg, w.turn())
	if len(sum.Changes) != 0 {
		t.Fatalf("a turn with no edits saved %+v", sum.Changes)
	}
}

func TestANodeTurnNeverUploadsOnAServerTurn(t *testing.T) {
	w, up := uploadWorld(t)
	w.put(w.world.alice, w.team, "big.md", bigBody(400, "abc"))
	p := w.svc.Prepare(bg, w.turn())
	if !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if len(up.calls) != 0 {
		t.Fatalf("an upload was made for a server turn: %v", up.calls)
	}
	if got, _ := w.fw.read(w.conv, "Team/big.md"); len(got) != 400 {
		t.Fatalf("the server's worker holds %d bytes", len(got))
	}
}

func TestANodeUploadCutAtRandomOffsetsResumesToTheRightHash(t *testing.T) {
	for seed := int64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			w, up := uploadWorld(t)
			rng := rand.New(rand.NewSource(seed))
			big := bigBody(9000+rng.Intn(1000), fmt.Sprintf("%d-abcdefghij", seed))
			w.put(w.world.alice, w.team, "big.md", big)
			cuts := 0
			up.fault = func(op string, call int) (int, error) {
				if rng.Intn(3) != 0 || cuts >= 5 {
					return 0, nil
				}
				cuts++
				return rng.Intn(5000), fmt.Errorf("%w: cut", cliworker.ErrUnreachable)
			}
			p := w.svc.Prepare(bg, w.onNode())
			if !p.Available || p.Summary.Unavailable != "" {
				t.Fatalf("prepared = %+v (cuts %d)", p, cuts)
			}
			if got, _ := w.alice.read(w.conv, "Team/big.md"); got != big {
				t.Fatalf("the file differs after %d cuts", cuts)
			}
			if cuts > 0 && up.called("start") < 2 {
				t.Fatalf("%d cuts and %d starts", cuts, up.called("start"))
			}
		})
	}
}

func TestANodeUploadThatKeepsFailingGivesUpAndLeavesNoFolder(t *testing.T) {
	w, up := uploadWorld(t)
	w.put(w.world.alice, w.team, "big.md", bigBody(400, "abc"))
	up.fault = func(op string, _ int) (int, error) {
		if op == "append" {
			return 0, fmt.Errorf("%w: down", cliworker.ErrUnreachable)
		}
		return 0, nil
	}
	p := w.svc.Prepare(bg, w.onNode())
	if p.Available || p.Summary.Unavailable != clifiles.ReasonComputer {
		t.Fatalf("prepared = %+v", p)
	}
	if got := w.alice.paths(w.conv); len(got) != 0 {
		t.Fatalf("a half-sent folder is left: %v", got)
	}
	if n := w.rowCount(w.conv); n != 0 {
		t.Fatalf("%d rows are left", n)
	}
	if up.called("start") > 8 {
		t.Fatalf("%d starts: the retries are not bounded", up.called("start"))
	}
}

func TestANodeUploadWhoseBytesDoNotMatchIsRefusedAndTheFolderIsDropped(t *testing.T) {
	w, up := uploadWorld(t)
	w.put(w.world.alice, w.team, "big.md", bigBody(400, "abc"))
	up.flip = true
	p := w.svc.Prepare(bg, w.onNode())
	if p.Available || p.Summary.Unavailable != clifiles.ReasonFailed {
		t.Fatalf("prepared = %+v", p)
	}
	if got := w.alice.paths(w.conv); len(got) != 0 {
		t.Fatalf("a refused file is on the node: %v", got)
	}
	if up.called("start") != 1 {
		t.Fatalf("a refused hash was retried: %v", up.calls)
	}
}

func TestANodeUploadFinishAnswerThatIsNotTheFileIsNeverBelieved(t *testing.T) {
	for name, lie := range map[string]func(cliworker.FileState) cliworker.FileState{
		"another path": func(s cliworker.FileState) cliworker.FileState { s.Path = "Team/other.md"; return s },
		"another size": func(s cliworker.FileState) cliworker.FileState { s.Size++; return s },
		"another hash": func(s cliworker.FileState) cliworker.FileState { s.SHA256 = sum("x"); return s },
	} {
		t.Run(name, func(t *testing.T) {
			w, up := uploadWorld(t)
			w.put(w.world.alice, w.team, "big.md", bigBody(400, "abc"))
			up.lie = lie
			p := w.svc.Prepare(bg, w.onNode())
			if p.Available {
				t.Fatalf("prepared = %+v", p)
			}
			if got := w.alice.paths(w.conv); len(got) != 0 {
				t.Fatalf("the folder was kept: %v", got)
			}
		})
	}
}

func TestANodeUploadWhoseFinishAnswerWasLostIsFinishedAgainNeverRestarted(t *testing.T) {
	w, up := uploadWorld(t)
	big := bigBody(400, "abc")
	w.put(w.world.alice, w.team, "big.md", big)
	lost := false
	up.fault = func(op string, _ int) (int, error) {
		if op == "finish" && !lost {
			lost = true
			return 0, fmt.Errorf("%w: the answer was lost", cliworker.ErrUnreachable)
		}
		return 0, nil
	}
	p := w.svc.Prepare(bg, w.onNode())
	if !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got, _ := w.alice.read(w.conv, "Team/big.md"); got != big {
		t.Fatalf("the file = %.20q", got)
	}
	if up.called("start") != 1 || up.called("finish") != 2 {
		t.Fatalf("calls = %v", up.calls)
	}
}

func TestANodeUploadFindingAnotherFileAtTheDestinationNeverDeletesIt(t *testing.T) {
	w, up := uploadWorld(t)
	w.put(w.world.alice, w.team, "big.md", bigBody(400, "abc"))
	up.fault = func(op string, _ int) (int, error) {
		if op == "start" {
			w.alice.mu.Lock()
			w.alice.disk[w.conv]["Team/big.md"] = &diskFile{body: "a local edit", mtime: 1}
			w.alice.mu.Unlock()
		}
		return 0, nil
	}
	p := w.svc.Prepare(bg, w.onNode())
	if p.Available {
		t.Fatalf("prepared = %+v, calls %v", p, up.calls)
	}
	if up.called("finish") != 1 {
		t.Fatalf("calls = %v", up.calls)
	}
	for _, r := range w.alice.putRemoves[1:] {
		if slices.Contains(r, "Team/big.md") {
			t.Fatalf("the file at the destination was removed: %v", w.alice.putRemoves)
		}
	}
}

func TestANodeWithNoUploadsGetsEveryFileByTarAndIsNotAskedAgain(t *testing.T) {
	for name, absent := range map[string]error{"windows": cliworker.ErrUnavailable, "an older node": cliworker.ErrNotFound} {
		t.Run(name, func(t *testing.T) {
			w, up := uploadWorld(t)
			big := bigBody(400, "abc")
			w.put(w.world.alice, w.team, "big.md", big)
			w.put(w.world.alice, w.team, "small.md", "tiny")
			up.absent = absent
			p := w.svc.Prepare(bg, w.onNode())
			if !p.Available || p.Summary.Unavailable != "" {
				t.Fatalf("prepared = %+v", p)
			}
			if got, _ := w.alice.read(w.conv, "Team/big.md"); got != big {
				t.Fatalf("the big file = %.20q", got)
			}
			if got, _ := w.alice.read(w.conv, "Team/small.md"); got != "tiny" {
				t.Fatalf("the small file = %q", got)
			}
			w.svc.Finish(bg, w.turn())
			w.put(w.world.alice, w.team, "other.md", bigBody(400, "xyz"))
			if p := w.svc.Prepare(bg, w.onNode()); !p.Available {
				t.Fatalf("prepared again = %+v", p)
			}
			if up.called("start") != 1 {
				t.Fatalf("the node was asked %d times", up.called("start"))
			}
		})
	}
}

func TestANodeUploadOfAChangedFileRemovesTheOldOneFirst(t *testing.T) {
	w, up := uploadWorld(t)
	first := bigBody(400, "abc")
	w.put(w.world.alice, w.team, "big.md", first)
	if p := w.svc.Prepare(bg, w.onNode()); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	w.svc.Finish(bg, w.turn())
	second := bigBody(500, "xyz")
	w.put(w.world.alice, w.team, "big.md", second)
	if p := w.svc.Prepare(bg, w.onNode()); !p.Available {
		t.Fatalf("prepared again = %+v", p)
	}
	if got, _ := w.alice.read(w.conv, "Team/big.md"); got != second {
		t.Fatalf("the file = %.20q", got)
	}
	if up.called("finish") != 2 {
		t.Fatalf("calls = %v", up.calls)
	}
}

func TestANodeUploadWaitsForRoomAndTriesAgain(t *testing.T) {
	w, up := uploadWorld(t)
	big := bigBody(400, "abc")
	w.put(w.world.alice, w.team, "big.md", big)
	full := 2
	up.fault = func(op string, _ int) (int, error) {
		if op == "start" && full > 0 {
			full--
			return 0, cliworker.ErrUploadFull
		}
		return 0, nil
	}
	if p := w.svc.Prepare(bg, w.onNode()); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if up.called("start") != 3 {
		t.Fatalf("starts = %d", up.called("start"))
	}
}
