package starterpacks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"reflect"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestListShowsTheBundledPacksAndWhatTheLedgerHolds(t *testing.T) {
	w := newWorld(t)
	list, err := w.svc.List(context.Background(), w.ann, w.ws, LocalePTBR)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, list)
	if list.Locale != LocalePTBR || len(list.Packs) == 0 {
		t.Fatalf("list = %+v", list)
	}
	pack := list.Packs[0]
	if pack.ID != "team-basics" || pack.Name != "Básico para equipes" || pack.Counts.Spaces != 1 || pack.Counts.Skills != 3 || len(pack.Items) == 0 {
		t.Fatalf("pack = %+v", pack)
	}
	for _, it := range pack.Items {
		if it.Applied {
			t.Fatalf("%s applied before any apply", it.Key)
		}
	}
	w.mustRun(w.ann, w.ws, spaceAndBoard...)
	list, err = w.svc.List(context.Background(), w.ann, w.ws, LocaleEN)
	if err != nil {
		t.Fatal(err)
	}
	applied := map[string]bool{}
	for _, it := range list.Packs[0].Items {
		applied[it.Key] = it.Applied
	}
	if !applied["team"] || !applied["team-tasks"] || applied["meeting-notes"] {
		t.Fatalf("applied = %v", applied)
	}
	other, err := w.svc.List(context.Background(), w.carl, w.other, LocaleEN)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range other.Packs[0].Items {
		if it.Applied {
			t.Fatalf("workspace %d shows %s of another workspace's ledger", w.other, it.Key)
		}
	}
}

func TestListIsForAdminsAndKnownLanguagesOnly(t *testing.T) {
	w := newWorld(t)
	for name, c := range map[string]struct {
		caller, ws int64
		locale     string
		status     int
		code       apierr.Code
	}{
		"a member":       {w.bob, w.ws, LocaleEN, http.StatusForbidden, apierr.CodeAdminOnly},
		"an outsider":    {w.carl, w.ws, LocaleEN, http.StatusForbidden, apierr.CodeAdminOnly},
		"a language":     {w.ann, w.ws, "fr", http.StatusBadRequest, apierr.CodeStarterPackLocale},
		"empty language": {w.ann, w.ws, "", http.StatusBadRequest, apierr.CodeStarterPackLocale},
	} {
		_, err := w.svc.List(context.Background(), c.caller, c.ws, c.locale)
		var api *apierr.Error
		if !errors.As(err, &api) || api.Status != c.status || api.Code != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEveryRefusalReasonHasATranslatedCode(t *testing.T) {
	reasons := map[Reason]bool{}
	typ := reflect.TypeFor[Reason]()
	for _, r := range AllReasons() {
		reasons[r] = true
		if r.Code() == "" {
			t.Errorf("reason %q has no code", r)
		}
	}
	if len(reasons) != len(reasonCodes) || typ.Kind() != reflect.String {
		t.Fatal("the reasons and their codes differ")
	}
	for _, r := range []Reason{ReasonNotWritable, ReasonLimit, ReasonQuota, ReasonWorkspaceClosing, ReasonTemplateMissing, ReasonNeedsItem, ReasonNotSupportedYet,
		ReasonWriteRefused, ReasonWriteFailed, ReasonTemplateNotSafe, ReasonTemplateNoRoles, ReasonNeedsBoard} {
		if !reasons[r] {
			t.Errorf("reason %q is not in the list", r)
		}
		if got, want := string(r.Code()), "starter_pack_"+string(r); got != want {
			t.Errorf("reason %q has code %q, want %q", r, got, want)
		}
	}
	for _, locale := range []string{"en", "pt-BR"} {
		raw, err := os.ReadFile("../../web/src/i18n/locales/" + locale + "/errors.json")
		if err != nil {
			t.Fatal(err)
		}
		var file struct {
			Errors map[string]any `json:"errors"`
		}
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatal(err)
		}
		codes := []apierr.Code{apierr.CodeStarterPackBusy, apierr.CodeStarterPackRate}
		for _, r := range AllReasons() {
			codes = append(codes, r.Code())
		}
		for _, c := range codes {
			if text, _ := file.Errors[string(c)].(string); text == "" {
				t.Errorf("%s: errors.%s is not translated", locale, c)
			}
		}
	}
}
