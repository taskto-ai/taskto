package serversettings

import (
	"context"
	"testing"
)

func TestAnUnsetSettingShowsTheValueItsConsumerUses(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	for name, want := range map[string]string{
		"kb_max_file_size":          "2GiB",
		"kb_large_file_size":        "50MiB",
		"kb_max_repo_size":          "1GiB",
		"kb_max_unversioned_size":   "20GiB",
		"search_vector_cache":       "1GiB",
		"push_contact":              "https://taskto.ai",
		"provider_egress_workspace": "any",
		"provider_egress_personal":  "any",
		"smtp_egress":               "any",
		"integration_egress":        "public",
		"app_gallery_egress":        "public",
	} {
		if got := find(t, s, name); got.Value != want || got.Source != SourceDefault {
			t.Errorf("%s: value %q from %s, want %q from the default", name, got.Value, got.Source, want)
		}
	}
}

func TestSavingWhatTheServerAlreadyUsesDoesNotWaitForARestart(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s := w.service(host(t, nil, nil), "kb_max_file_size", "push_contact")
	if _, err := s.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, w.op, []Change{Set("kb_max_file_size", "2GiB"), Set("push_contact", "https://taskto.ai")}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kb_max_file_size", "push_contact"} {
		if got := find(t, s, name); got.PendingRestart || got.Source != SourceScreen {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if err := s.Update(ctx, w.op, []Change{Set("kb_max_file_size", "3GiB")}); err != nil {
		t.Fatal(err)
	}
	if got := find(t, s, "kb_max_file_size"); !got.PendingRestart || got.Value != "3GiB" {
		t.Fatalf("a different size: %+v", got)
	}
}

func TestAnUnsetPathOrThresholdShowsWhatTheConsumerWorksOut(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, []string{"-data-dir", "/srv/taskto", "-kb-max-file-size", "9MiB"}, nil))
	for name, want := range map[string]string{
		"dictation_cache":    "/srv/taskto/cache/dictation",
		"speech_cache":       "/srv/taskto/cache/speech",
		"addons_dir":         "/srv/taskto/addons",
		"kb_large_file_size": "9MiB",
	} {
		if got := find(t, s, name); got.Value != want || got.Source != SourceDefault {
			t.Errorf("%s: value %q from %s, want %q", name, got.Value, got.Source, want)
		}
	}
	roomy := w.service(host(t, []string{"-kb-max-file-size", "4GiB"}, nil))
	if got := find(t, roomy, "kb_large_file_size"); got.Value != "50MiB" {
		t.Errorf("under a larger maximum the threshold is its default: %q", got.Value)
	}
	chosen := w.service(host(t, []string{"-kb-large-file-size", "10MiB"}, nil))
	if got := find(t, chosen, "kb_large_file_size"); got.Value != "10MiB" || got.Source != SourceHost {
		t.Errorf("a threshold the host sets: %+v", got)
	}
}
