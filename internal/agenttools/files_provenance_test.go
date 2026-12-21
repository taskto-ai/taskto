package agenttools

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/integrations"
)

const probeRetrieved = "2026-03-05T06:07:08.000Z"

var probeModified = "2026-03-04T05:06:07.000Z"

type sourcedProbe struct {
	fileToolsProbe
	refuse bool
	noText bool
	during func()
}

func (p *sourcedProbe) provenance(integration int64, id string, modified *string) integrations.FileProvenance {
	return integrations.FileProvenance{Ref: integrations.FileRef(integration, id), Source: "Team Drive", ModifiedAt: modified, RetrievedAt: probeRetrieved}
}

func (p *sourcedProbe) SearchFilesSourced(_ context.Context, workspace, integration, user int64, _, _, _ string) (integrations.SourcedFileList, error) {
	p.workspace, p.integration, p.user = workspace, integration, user
	return integrations.SourcedFileList{Items: []integrations.SourcedFile{
		{ID: "abc", Name: "Report", FileProvenance: p.provenance(integration, "abc", &probeModified)},
		{ID: "old", Name: "Old", FileProvenance: p.provenance(integration, "old", nil)},
	}}, nil
}

func (p *sourcedProbe) ReadFileSourced(_ context.Context, workspace, integration, user int64, id string) (integrations.FileRead, error) {
	p.workspace, p.integration, p.user, p.readID = workspace, integration, user, id
	if p.refuse {
		return integrations.FileRead{}, errNotFound
	}
	if p.during != nil {
		p.during()
	}
	if p.noText {
		return integrations.FileRead{Text: "This file is a PDF: ask the person to export it as text.", FileProvenance: p.provenance(integration, "canonical", nil)}, nil
	}
	return integrations.FileRead{Text: "hello", HasText: true, FileProvenance: p.provenance(integration, "canonical", nil)}, nil
}

func (w *world) recordedReads(conv int64) []string {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT ref || '|' || source || '|' || coalesce(modified_at, 'null') || '|' || retrieved_at FROM conversation_file_reads WHERE conversation_id = ? ORDER BY ref`, conv)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestReadFileCarriesItsProvenanceAndTheConversationRecordsIt(t *testing.T) {
	w := newWorld(t)
	w.tools.o.FileService = &sourcedProbe{}
	out := w.ok(w.aliceConv, "read_file", map[string]any{"ref": "drive:7:abc"})
	if out["content"] != "hello" || out["ref"] != "drive:7:canonical" || out["source"] != "Team Drive" || out["retrievedAt"] != probeRetrieved {
		t.Fatalf("read = %v", out)
	}
	if v, present := out["modifiedAt"]; !present || v != nil {
		t.Fatalf("modifiedAt = %v (present %v), want null", v, present)
	}
	if got := w.recordedReads(w.aliceConv); len(got) != 1 || got[0] != "drive:7:canonical|Team Drive|null|"+probeRetrieved {
		t.Fatalf("recorded = %v", got)
	}
	if got := w.recordedReads(w.bobConv); len(got) != 0 {
		t.Fatalf("another conversation recorded the read: %v", got)
	}
}

func TestSearchFilesCarriesProvenanceAndRecordsNoRead(t *testing.T) {
	w := newWorld(t)
	w.tools.o.FileService = &sourcedProbe{}
	_, raw := w.call(w.aliceConv, "search_files", map[string]any{"integration": 7, "query": "plan"})
	body, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Items []struct {
			ID, Ref, Source, RetrievedAt string
			ModifiedAt                   *string
		}
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 2 || got.Items[0].Ref != "drive:7:abc" || got.Items[0].Source != "Team Drive" || got.Items[0].RetrievedAt != probeRetrieved ||
		got.Items[0].ModifiedAt == nil || *got.Items[0].ModifiedAt != probeModified || got.Items[1].ModifiedAt != nil {
		t.Fatalf("search = %s", body)
	}
	if reads := w.recordedReads(w.aliceConv); len(reads) != 0 {
		t.Fatalf("a search recorded reads: %v", reads)
	}
}

func TestAFileReadRecordsNothingWhenItIsRefused(t *testing.T) {
	t.Run("by the source", func(t *testing.T) {
		w := newWorld(t)
		w.tools.o.FileService = &sourcedProbe{refuse: true}
		if code, _ := w.call(w.aliceConv, "read_file", map[string]any{"ref": "drive:7:abc"}); code == http.StatusOK {
			t.Fatal("a refused read succeeded")
		}
		if reads := w.recordedReads(w.aliceConv); len(reads) != 0 {
			t.Fatalf("a refused read was recorded: %v", reads)
		}
	})
	t.Run("because others read the conversation", func(t *testing.T) {
		w := newWorld(t)
		w.tools.o.FileService = &sourcedProbe{}
		w.share(w.aliceConv, w.bob, "viewer")
		if code, _ := w.call(w.aliceConv, "read_file", map[string]any{"ref": "drive:7:abc"}); code != http.StatusForbidden {
			t.Fatalf("a read in a shared conversation = %d", code)
		}
		if reads := w.recordedReads(w.aliceConv); len(reads) != 0 {
			t.Fatalf("a read in a shared conversation was recorded: %v", reads)
		}
	})
}

func TestAFileReadWithNoConversationCarriesProvenanceAndRecordsNothing(t *testing.T) {
	w := newWorld(t)
	w.tools.o.FileService = &sourcedProbe{}
	got, err := w.tools.Call(t.Context(), Caller{Workspace: w.one, User: w.alice}, "read_file", json.RawMessage(`{"ref":"drive:7:abc"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(got, &out); err != nil || out["ref"] != "drive:7:canonical" || out["source"] != "Team Drive" {
		t.Fatalf("read = %s, %v", got, err)
	}
	if n := w.insert(`SELECT count(*) FROM conversation_file_reads`); n != 0 {
		t.Fatalf("%d reads recorded with no conversation", n)
	}
}

func TestAReadThatReturnedNoTextIsNotListed(t *testing.T) {
	w := newWorld(t)
	w.tools.o.FileService = &sourcedProbe{noText: true}
	out := w.ok(w.aliceConv, "read_file", map[string]any{"ref": "drive:7:abc"})
	if out["ref"] != "drive:7:canonical" || out["source"] != "Team Drive" {
		t.Fatalf("read = %v", out)
	}
	if reads := w.recordedReads(w.aliceConv); len(reads) != 0 {
		t.Fatalf("a read that returned no text was listed: %v", reads)
	}
}

func TestAReadWhoseApprovalEndedBeforeItWasDeliveredIsNotListed(t *testing.T) {
	w := newWorld(t)
	w.require("external")
	probe := &sourcedProbe{}
	w.tools.o.FileService = probe
	args := json.RawMessage(`{"ref":"drive:7:abc"}`)
	w.allowed(w.aliceChat(), "read_file", args)
	probe.during = func() { w.exec(`DELETE FROM agent_tool_approvals WHERE conversation_id = ?`, w.aliceConv) }
	if err := w.invoke(w.aliceChat(), "read_file", args); err == nil {
		t.Fatal("a read whose approval ended while it ran was delivered")
	}
	if probe.readID != "abc" {
		t.Fatalf("the read never reached the source: %+v", probe)
	}
	if reads := w.recordedReads(w.aliceConv); len(reads) != 0 {
		t.Fatalf("a read that was refused after its approval ended was listed: %v", reads)
	}
}

func TestAnApprovedReadIsListed(t *testing.T) {
	w := newWorld(t)
	w.require("external")
	w.tools.o.FileService = &sourcedProbe{}
	args := json.RawMessage(`{"ref":"drive:7:abc"}`)
	w.allowed(w.aliceChat(), "read_file", args)
	if err := w.invoke(w.aliceChat(), "read_file", args); err != nil {
		t.Fatal(err)
	}
	if reads := w.recordedReads(w.aliceConv); len(reads) != 1 {
		t.Fatalf("an approved read was not listed: %v", reads)
	}
}
