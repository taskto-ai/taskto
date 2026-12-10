package export

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIdleWriterRefusesBytesOnceItsContextEnds(t *testing.T) {
	rec := httptest.NewRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	out := &idleWriter{ctx: ctx, w: rec, rc: http.NewResponseController(rec), idle: time.Minute}
	if _, err := out.Write([]byte("before")); err != nil {
		t.Fatalf("write before the end: %v", err)
	}
	cancel()
	n, err := out.Write([]byte("after"))
	if !errors.Is(err, context.Canceled) || n != 0 {
		t.Fatalf("write after the end = %d, %v; want 0, context canceled", n, err)
	}
	if got := rec.Body.String(); got != "before" {
		t.Fatalf("the client received %q after the context ended", got)
	}
}

func TestClosingTheZipWaitsForTheContext(t *testing.T) {
	var buf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	ex := &run{zw: zip.NewWriter(&buf)}
	if _, err := ex.zw.Create("a.txt"); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := ex.closeZip(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("closing after the end = %v, want context canceled", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("the archive's end was flushed after the context ended: %d bytes", buf.Len())
	}
}
