package nodes

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestAwaitNodeReady(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		ok            bool
	}{
		{"marker", readinessMarker, true},
		{"empty", "", false},
		{"partial", readinessMarker[:5], false},
		{"invalid", "wrong", false},
		{"extra", readinessMarker + "x", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer, err := newReadinessPipe()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := writer.WriteString(tc.message); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			err = awaitNodeReady(reader, time.Now().Add(time.Second))
			if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrNodeNotReady)) {
				t.Fatalf("unexpected result: %v", err)
			}
			if _, err := reader.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("reader still open: %v", err)
			}
		})
	}
}

func TestAwaitNodeReadyDeadline(t *testing.T) {
	reader, writer, err := newReadinessPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.WriteString(readinessMarker); err != nil {
		t.Fatal(err)
	}
	if err := awaitNodeReady(reader, time.Now().Add(50*time.Millisecond)); !errors.Is(err, ErrNodeNotReady) {
		t.Fatalf("expected refusal: %v", err)
	}
	if _, err := reader.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("reader still open: %v", err)
	}
}

func TestSignalNodeReady(t *testing.T) {
	for _, fail := range []bool{false, true} {
		reader, writer, err := newReadinessPipe()
		if err != nil {
			t.Fatal(err)
		}
		protectionErr := errors.New("protection failed")
		err = signalNodeReady(writer, func() error {
			if fail {
				return protectionErr
			}
			return nil
		})
		if fail != errors.Is(err, protectionErr) {
			t.Fatalf("protection result: %v", err)
		}
		if _, err := writer.WriteString("x"); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("writer still open: %v", err)
		}
		err = awaitNodeReady(reader, time.Now().Add(time.Second))
		if (err != nil) != fail {
			t.Fatalf("readiness result: %v", err)
		}
	}
}
