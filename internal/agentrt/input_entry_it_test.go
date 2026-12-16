package agentrt

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func inputKinds(t *testing.T, s *sidecar, conv int64) (inputs int) {
	t.Helper()
	raw, err := s.client.Entries(ctxFor(t), conv, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var page entryPage
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Entries {
		if e.Kind == "taskto.input" {
			inputs++
		}
	}
	return inputs
}

func userTexts(t *testing.T, s *sidecar, conv int64, text string) (n int) {
	t.Helper()
	msgs, err := s.client.Messages(ctxFor(t), conv)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Role == "user" && m.Text == text {
			n++
		}
	}
	return n
}

func TestARetriedInputWithTheSameRequestIDStoresOneEntry(t *testing.T) {
	s := startSidecar(t)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	in := Input{
		Content:   "once",
		RequestID: "retry-1",
		Entry:     &InputEntry{Kind: "taskto.input", Data: json.RawMessage(`{"v":1,"author":7}`)},
	}
	first, err := s.client.Submit(ctx, conv, in)
	if err != nil {
		t.Fatal(err)
	}
	immediate, err := s.client.Submit(ctx, conv, in)
	if err != nil || immediate != first {
		t.Fatalf("a retry before the first settled = %d, %v; want submission %d", immediate, err, first)
	}
	if settled, err := s.client.Wait(ctx, first); err != nil || settled.Status != "done" {
		t.Fatalf("wait = %+v, %v; want done", settled, err)
	}
	late, err := s.client.Submit(ctx, conv, in)
	if err != nil || late != first {
		t.Fatalf("a retry after the first settled = %d, %v; want submission %d", late, err, first)
	}
	if settled, err := s.client.Wait(ctx, late); err != nil || settled.Status != "done" {
		t.Fatalf("wait for the retry = %+v, %v; want done", settled, err)
	}
	if n := inputKinds(t, s, conv); n != 1 {
		t.Fatalf("%d taskto.input entries after three sends with one request id, want 1", n)
	}
	if n := userTexts(t, s, conv, "once"); n != 1 {
		t.Fatalf("the model saw the message %d times, want 1", n)
	}

	other := in
	other.RequestID = "retry-2"
	if _, err := s.client.Submit(ctx, conv, other); err != nil {
		t.Fatal(err)
	}
	if n := inputKinds(t, s, conv); n != 2 {
		t.Fatalf("%d taskto.input entries after a send with a new request id, want 2", n)
	}
}

func entryOfBytes(size int, unit string) json.RawMessage {
	const frame = len(`{"text":""}`)
	room := size - frame
	width := len(unit)
	return json.RawMessage(`{"text":"` + strings.Repeat(unit, room/width) + strings.Repeat("x", room%width) + `"}`)
}

func TestTheSidecarBoundsEntryDataInBytes(t *testing.T) {
	s := startSidecar(t)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, unit := range []string{"x", "é", "😀"} {
		exact := entryOfBytes(4096, unit)
		if len(exact) != 4096 {
			t.Fatalf("the %q fixture is %d bytes, want 4096", unit, len(exact))
		}
		sub, err := s.client.Submit(ctx, conv, Input{Content: "fits", Entry: &InputEntry{Kind: "taskto.input", Data: exact}})
		if err != nil {
			t.Fatalf("entry data of exactly 4096 bytes of %q was refused: %v", unit, err)
		}
		if settled, err := s.client.Wait(ctx, sub); err != nil || settled.Status != "done" {
			t.Fatalf("wait = %+v, %v; want done", settled, err)
		}
		over := entryOfBytes(4097, unit)
		if _, err := s.client.Submit(ctx, conv, Input{Content: "too big", Entry: &InputEntry{Kind: "taskto.input", Data: over}}); err == nil || !strings.Contains(err.Error(), "400") {
			t.Fatalf("entry data of 4097 bytes of %q: err = %v, want a 400", unit, err)
		}
	}
	if n := userTexts(t, s, conv, "too big"); n != 0 {
		t.Fatalf("a refused entry still reached the model %d times", n)
	}
}

func TestAdmissionProofFollowsTheOriginalSubmission(t *testing.T) {
	s := startSidecar(t)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	proof := strings.Repeat("a", 64)
	first, err := s.client.SubmitWithProof(ctx, conv, Input{Content: "original", RequestID: "proof", AdmissionProof: proof})
	if err != nil || first.SubmissionID == 0 || first.AdmissionProof != proof {
		t.Fatalf("first = %+v, %v", first, err)
	}
	retry, err := s.client.SubmitWithProof(ctx, conv, Input{Content: "changed", RequestID: "proof", AdmissionProof: strings.Repeat("b", 64)})
	want := first
	want.Created = false
	if err != nil || !first.Created || retry != want {
		t.Fatalf("retry = %+v, %v; want %+v of the first %+v", retry, err, want, first)
	}
	legacy, err := s.client.Submit(ctx, conv, Input{Content: "legacy", RequestID: "legacy"})
	if err != nil {
		t.Fatal(err)
	}
	unproven, err := s.client.SubmitWithProof(ctx, conv, Input{Content: "changed", RequestID: "legacy", AdmissionProof: proof})
	if err != nil || unproven.SubmissionID != legacy || unproven.AdmissionProof != "" {
		t.Fatalf("legacy retry = %+v, %v; want %d without proof", unproven, err, legacy)
	}
}

func TestAdmissionProofRequiresARequestIDAndAValidProof(t *testing.T) {
	s := startSidecar(t)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []Input{
		{Content: "missing request", AdmissionProof: strings.Repeat("a", 64)},
		{Content: "invalid proof", RequestID: "bad", AdmissionProof: "bad"},
	} {
		if _, err := s.client.SubmitWithProof(ctx, conv, in); err == nil || !strings.Contains(err.Error(), "400") {
			t.Fatalf("submit %+v: %v; want 400", in, err)
		}
	}
}

func TestRejectWhenBusyRefusesANewInputAndAnswersARetry(t *testing.T) {
	s := startSidecar(t)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.client.Watch(ctx, conv)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	idle, err := s.client.Submit(ctx, conv, Input{Content: "first", WhenBusy: "reject", RequestID: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	if settled, err := s.client.Wait(ctx, idle); err != nil || settled.Status != "done" {
		t.Fatalf("wait = %+v, %v", settled, err)
	}
	if _, err := s.client.Submit(ctx, conv, Input{Content: "tool:pause_safe:1200"}); err != nil {
		t.Fatal(err)
	}
	waitForOps(t, w, "waited 200ms")
	_, err = s.client.Submit(ctx, conv, Input{Content: "second", WhenBusy: "reject", RequestID: "busy"})
	var refused *StatusError
	if !errors.As(err, &refused) || refused.Code != http.StatusConflict || refused.Reason != "busy" {
		t.Fatalf("submit while busy = %v; want a 409 busy", err)
	}
	retry, err := s.client.Submit(ctx, conv, Input{Content: "first", WhenBusy: "reject", RequestID: "idle"})
	if err != nil || retry != idle {
		t.Fatalf("retry while busy = %d, %v; want %d", retry, err, idle)
	}
}
