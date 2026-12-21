package nodejobs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAStateWrittenWhileAReaderHoldsTheFileOpenLandsOnceItLetsGo(t *testing.T) {
	dir := t.TempDir()
	if err := writeState(dir, State{Status: Running, Started: 1}); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(filepath.Join(dir, stateName))
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(200 * time.Millisecond)
		_ = reader.Close()
	}()
	if err := writeState(dir, State{Status: Stopped, Started: 1, Ended: 2}); err != nil {
		t.Fatalf("write while a reader held the file: %v", err)
	}
	<-released
	state, err := readState(dir)
	if err != nil || state.Status != Stopped {
		t.Fatalf("state %+v, err %v", state, err)
	}
}
