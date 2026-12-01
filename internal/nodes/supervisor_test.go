package nodes

import (
	"errors"
	"testing"
	"time"
)

type testNodeChild struct{ killed, waited bool }

func (c *testNodeChild) Kill() error { c.killed = true; return nil }
func (c *testNodeChild) Wait() error { c.waited = true; return nil }

func TestStartGateWhenReady(t *testing.T) {
	for _, tc := range []struct {
		name        string
		message     string
		closeWriter bool
		gateErr     bool
		wantGate    bool
		wantErr     bool
	}{
		{"ready", readinessMarker, true, false, true, false},
		{"refused", "refused", true, false, false, true},
		{"timeout", readinessMarker, false, false, false, true},
		{"gate error", readinessMarker, true, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer, err := newReadinessPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			if _, err := writer.WriteString(tc.message); err != nil {
				t.Fatal(err)
			}
			if tc.closeWriter {
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
			}
			child := &testNodeChild{}
			called := false
			gateErr := errors.New("gate failed")
			err = startGateWhenReady(child, reader, time.Now().Add(50*time.Millisecond), func() error {
				called = true
				if !tc.closeWriter {
					t.Error("gate started before readiness EOF")
				}
				if tc.gateErr {
					return gateErr
				}
				return nil
			})
			if (err != nil) != tc.wantErr || called != tc.wantGate {
				t.Fatalf("error %v, gate called %v", err, called)
			}
			if tc.gateErr && !errors.Is(err, gateErr) {
				t.Fatalf("lost gate error: %v", err)
			}
			if child.killed != tc.wantErr || child.waited != tc.wantErr {
				t.Fatalf("cleanup: %+v", child)
			}
		})
	}
}

func TestStartGateWhenReadyCleansUpOnPanic(t *testing.T) {
	reader, writer, err := newReadinessPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := signalNodeReady(writer, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	child := &testNodeChild{}
	const panicValue = "gate startup panic"
	func() {
		defer func() {
			if got := recover(); got != panicValue {
				t.Fatalf("recovered %v, want %v", got, panicValue)
			}
		}()
		_ = startGateWhenReady(child, reader, time.Now().Add(time.Second), func() error {
			panic(panicValue)
		})
	}()
	if !child.killed || !child.waited {
		t.Fatalf("child left running after panic: %+v", child)
	}
}
