//go:build linux || darwin || windows

package nodes

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestTheNodeEndsWithTheAppThatStartedIt(t *testing.T) {
	reader, writer := io.Pipe()
	late := make(chan struct{})
	ctx := UntilAppEnds(context.Background(), reader, time.Millisecond, func() { close(late) })
	if _, err := writer.Write([]byte("anything the app writes\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
		t.Fatal("the node ended while the app held its pipe")
	case <-late:
		t.Fatal("the limit ran while the app held its pipe")
	case <-time.After(30 * time.Millisecond):
	}
	_ = writer.Close()
	for _, ended := range []<-chan struct{}{ctx.Done(), late} {
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("the node outlived its app")
		}
	}
}

func TestAnAppThatIsAlreadyGoneEndsTheNodeAtOnce(t *testing.T) {
	reader, writer := io.Pipe()
	_ = writer.Close()
	select {
	case <-UntilAppEnds(context.Background(), reader, time.Hour, func() {}).Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the node started without its app")
	}
}
