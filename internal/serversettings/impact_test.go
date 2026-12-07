package serversettings

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/quota"
)

type fakeUsage struct {
	asked []quota.Thresholds
	over  quota.Overage
	err   error
}

func (f *fakeUsage) Over(_ context.Context, t quota.Thresholds) (quota.Overage, error) {
	f.asked = append(f.asked, t)
	return f.over, f.err
}

func (w *world) previewing(args ...string) (*Service, *fakeUsage) {
	w.t.Helper()
	s := w.production(host(w.t, args, nil))
	u := &fakeUsage{over: quota.Overage{Workspaces: 3, WorkspacesOf: 9, PrivateSpaces: 4, PrivateSpacesOf: 20, RepoSpaces: 5, UnversionedSpaces: 6, Spaces: 30}}
	s.SetUsage(u)
	return s, u
}

func TestAPreviewCountsOnlyWhatALoweringPutsOver(t *testing.T) {
	w := newWorld(t)
	s, usage := w.previewing()
	ctx := context.Background()
	preview := func(changes ...Change) Impact {
		t.Helper()
		got, err := s.Impact(ctx, w.op, changes)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	got := preview(Set("storage_quota_user", "1GiB"))
	if want := []OverCount{{Setting: "storage_quota_user", Unit: UnitPrivateSpaces, Count: 4, Of: 20}}; !reflect.DeepEqual(got.Over, want) {
		t.Fatalf("a first quota: %+v", got.Over)
	}
	if !slices.Equal(usage.asked, []quota.Thresholds{{User: 1 << 30}}) {
		t.Fatalf("asked %+v: only the lowered limit is measured", usage.asked)
	}

	if err := s.Update(ctx, w.op, []Change{Set("storage_quota_user", "1GiB"), Set("storage_quota_workspace", "10GiB"), Set("kb_max_repo_size", "5GiB")}); err != nil {
		t.Fatal(err)
	}
	usage.asked = nil
	for name, batch := range map[string][]Change{
		"the same value":       {Set("storage_quota_user", "1GiB")},
		"a raise":              {Set("storage_quota_user", "2GiB"), Set("storage_quota_workspace", "20GiB"), Set("kb_max_repo_size", "6GiB")},
		"clearing a quota":     {Clear("storage_quota_user")},
		"the maximum file":     {Set("kb_max_file_size", "1GiB")},
		"a setting of no size": {Set("workspace_creation", "off")},
	} {
		if got := preview(batch...); len(got.Over) != 0 {
			t.Errorf("%s: %+v", name, got.Over)
		}
	}
	if len(usage.asked) != 0 {
		t.Fatalf("a change that lowers nothing measured the spaces: %+v", usage.asked)
	}

	got = preview(Set("storage_quota_workspace", "5GiB"), Set("storage_quota_user", "512MiB"), Set("kb_max_repo_size", "2GiB"), Set("kb_max_unversioned_size", "1GiB"))
	want := []OverCount{
		{Setting: "storage_quota_workspace", Unit: UnitWorkspaces, Count: 3, Of: 9},
		{Setting: "storage_quota_user", Unit: UnitPrivateSpaces, Count: 4, Of: 20},
		{Setting: "kb_max_repo_size", Unit: UnitSpaces, Count: 5, Of: 30},
		{Setting: "kb_max_unversioned_size", Unit: UnitSpaces, Count: 6, Of: 30},
	}
	if !reflect.DeepEqual(got.Over, want) {
		t.Fatalf("a batch: %+v", got.Over)
	}
	if last := usage.asked[len(usage.asked)-1]; last != (quota.Thresholds{Workspace: 5 << 30, User: 512 << 20, Repo: 2 << 30, Unversioned: 1 << 30}) {
		t.Fatalf("the batch asked %+v", last)
	}
}

func TestClearingToAShorterDefaultCountsAsALowering(t *testing.T) {
	w := newWorld(t)
	s, usage := w.previewing()
	ctx := context.Background()
	if err := s.Update(ctx, w.op, []Change{Set("kb_max_repo_size", "5GiB"), Set("kb_max_unversioned_size", "100GiB")}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Impact(ctx, w.op, []Change{Clear("kb_max_repo_size"), Clear("kb_max_unversioned_size")})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Over) != 2 || got.Settings[0].Value != "1GiB" || got.Settings[1].Value != "20GiB" {
		t.Fatalf("%+v", got)
	}
	if last := usage.asked[len(usage.asked)-1]; last != (quota.Thresholds{Repo: 1 << 30, Unversioned: 20 << 30}) {
		t.Fatalf("asked %+v", last)
	}
}

func TestAPreviewWritesAndAnnouncesNothingAndRecordsNoEvent(t *testing.T) {
	w := newWorld(t)
	s, _ := w.previewing()
	heard := 0
	s.Subscribe(func(config.Config) { heard++ })
	ctx := context.Background()
	if _, err := s.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	before := find(t, s, "storage_quota_user")
	batch := []Change{Set("storage_quota_user", "1GiB"), Set("kb_max_repo_size", "2GiB"), Set("workspace_creation", "off")}
	if _, err := s.Impact(ctx, w.op, batch); err != nil {
		t.Fatal(err)
	}
	if w.rows() != 0 || w.events() != 0 || heard != 0 {
		t.Fatalf("a preview wrote %d rows and %d events and told %d subscribers", w.rows(), w.events(), heard)
	}
	if after := find(t, s, "storage_quota_user"); !reflect.DeepEqual(after, before) {
		t.Fatalf("a preview changed the list: %+v", after)
	}
	refused := [][]Change{{Set("workspace_creation", "nobody")}, {Set("nope", "x")}, {Set("workspace_creation", "off"), Set("workspace_creation", "off")}}
	for _, b := range refused {
		if _, err := s.Impact(ctx, w.op, b); err == nil {
			t.Fatalf("%v was accepted", b)
		}
	}
	if w.rows() != 0 || w.events() != 0 {
		t.Fatal("a refused preview wrote something")
	}
}

func TestOnlyTheOperatorPreviews(t *testing.T) {
	w := newWorld(t)
	s, usage := w.previewing()
	for name, actor := range map[string]int64{"an admin of another workspace": w.admin, "a member": w.member, "nobody": 0} {
		if _, err := s.Impact(context.Background(), actor, []Change{Set("storage_quota_user", "1GiB")}); !errors.Is(err, ErrNotOperator) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w.exec(`UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`, w.op)
	if _, err := s.Impact(context.Background(), w.op, []Change{Set("storage_quota_user", "1GiB")}); !errors.Is(err, ErrNotOperator) {
		t.Errorf("a disabled operator: %v", err)
	}
	if len(usage.asked) != 0 {
		t.Fatal("a refused preview measured the spaces")
	}
}

func TestAPreviewAndTheSaveAgree(t *testing.T) {
	batches := map[string][]Change{
		"both thresholds of the large files": {Set("kb_large_file_size", "200MiB"), Set("kb_max_file_size", "1GiB")},
		"a clear to the default":             {Clear("kb_max_repo_size"), Set("storage_quota_user", "2GiB")},
		"a mix":                              {Set("workspace_creation", "admins"), Set("push_contact", "mailto:ops@example.org"), Set("search_vector_cache", "2GiB")},
	}
	refused := map[string][]Change{
		"a lower large size":      {Set("kb_large_file_size", "1MiB")},
		"a value no start takes":  {Set("storage_quota_user", "soon")},
		"a size over the ceiling": {Set("kb_max_repo_size", "2000000GiB")},
		"a setting twice":         {Set("push_contact", "mailto:a@example.org"), Set("push_contact", "mailto:b@example.org")},
		"a setting that isn't":    {Set("addr", ":9")},
	}
	for name, batch := range batches {
		w := newWorld(t)
		s, _ := w.previewing()
		ctx := context.Background()
		if err := s.Update(ctx, w.op, []Change{Set("kb_max_repo_size", "4GiB")}); err != nil {
			t.Fatal(err)
		}
		got, err := s.Impact(ctx, w.op, batch)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := s.Update(ctx, w.op, batch); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got.Settings) != len(batch) {
			t.Fatalf("%s: %d resolved for %d changes", name, len(got.Settings), len(batch))
		}
		for i, r := range got.Settings {
			if r.Name != batch[i].Name || r.Value != find(t, s, r.Name).Value {
				t.Errorf("%s: the preview said %+v, the save made %q", name, r, find(t, s, r.Name).Value)
			}
		}
	}
	for name, batch := range refused {
		w := newWorld(t)
		s, _ := w.previewing()
		ctx := context.Background()
		if err := s.Update(ctx, w.op, []Change{Set("kb_large_file_size", "100MiB")}); err != nil {
			t.Fatal(err)
		}
		_, previewed := s.Impact(ctx, w.op, batch)
		saved := s.Update(ctx, w.op, batch)
		var a, b *Error
		if !errors.As(previewed, &a) || !errors.As(saved, &b) || *a != *b {
			t.Errorf("%s: the preview said %v, the save %v", name, previewed, saved)
		}
	}
}

func TestAPreviewRefusesACombinationThatNoStartWouldTakeAsTheSaveDoes(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "smtp_host", "smtp_from", "smtp_port")
	ctx := context.Background()
	for name, batch := range map[string][]Change{
		"a host with no sender": {Set("smtp_host", "smtp.example.org")},
		"a port no start takes": {Set("smtp_from", "a@example.org"), Set("smtp_port", "99999")},
	} {
		_, previewed := s.Impact(ctx, w.op, batch)
		saved := s.Update(ctx, w.op, batch)
		var a, b *Error
		if !errors.As(previewed, &a) || !errors.As(saved, &b) || *a != *b || a.Kind != KindInvalid {
			t.Errorf("%s: the preview said %v, the save %v", name, previewed, saved)
		}
	}
	if w.rows() != 0 || w.events() != 0 {
		t.Fatalf("a refused batch left %d rows and %d events", w.rows(), w.events())
	}
}

func TestAPreviewOfAPinnedSettingIsRefusedAsTheSaveIs(t *testing.T) {
	w := newWorld(t)
	s, usage := w.previewing("-storage-quota-user", "2GiB")
	_, err := s.Impact(context.Background(), w.op, []Change{Set("storage_quota_user", "1GiB")})
	wantKind(t, err, KindPinned)
	if len(usage.asked) != 0 {
		t.Fatal("measured for a pinned setting")
	}
}

func TestAPreviewThatCannotMeasureFailsAndNamesNoSpace(t *testing.T) {
	w := newWorld(t)
	s, usage := w.previewing()
	usage.err = errors.New("a space at /secret/path is unreadable")
	if _, err := s.Impact(context.Background(), w.op, []Change{Set("storage_quota_user", "1GiB")}); !errors.Is(err, usage.err) {
		t.Fatalf("%v", err)
	}
	bare := w.production(host(t, nil, nil))
	if _, err := bare.Impact(context.Background(), w.op, []Change{Set("storage_quota_user", "1GiB")}); err == nil {
		t.Fatal("a preview with no usage source answered")
	}
	if got, err := bare.Impact(context.Background(), w.op, []Change{Set("workspace_creation", "off")}); err != nil || len(got.Over) != 0 {
		t.Fatalf("a preview that needs no counts: %v %+v", err, got)
	}
}

func TestAGuardedSettingIsNotPreviewedAndWritesNothing(t *testing.T) {
	w := newWorld(t)
	s, usage := w.previewing()
	for _, name := range editableNow {
		_, err := s.Impact(context.Background(), w.op, []Change{Set(name, "public"), Set("storage_quota_user", "1GiB")})
		refusal(t, err, KindProof, "")
	}
	if w.rows() != 0 || w.events() != 0 || len(usage.asked) != 0 {
		t.Fatalf("a refused preview wrote %d rows and %d events or measured", w.rows(), w.events())
	}
}
