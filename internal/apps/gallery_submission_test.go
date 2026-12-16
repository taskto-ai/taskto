package apps

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func TestSubmissionPreviewBuildsOnlyGenericInputs(t *testing.T) {
	fields := []Field{
		{Name: "private_code", Type: TypeString, MaxLength: 9017, Required: true},
		{Name: "company", Type: TypeChoice, Options: []string{"person@example.com", "private"}, OptionLabels: map[string]string{"private": "Confidential"}},
		{Type: TypeBoolean}, {Type: TypeDate}, {Type: TypeTime}, {Type: TypeNumber},
		{Type: TypeLocation}, {Type: TypeAttachment}, {Type: TypeBarcode}, {Type: TypeSignature}, {Type: "unknown"},
	}
	got, err := submissionForm(4, Collection{Fields: fields})
	if err != nil {
		t.Fatal(err)
	}
	if got.DraftVersion != 4 || got.Omitted != 5 {
		t.Fatalf("preview: %+v", got)
	}
	for _, forbidden := range []string{"private_code", "9017", "company", "person@example.com", "Confidential", "location", "attachment", "signature", "barcode", "unknown"} {
		if strings.Contains(got.Template, forbidden) {
			t.Fatalf("kept %q", forbidden)
		}
	}
	tpl, err := ParseTemplate([]byte(got.Template))
	if err != nil {
		t.Fatal(err)
	}
	d := tpl.Definition
	if len(d.Collection.Fields) != 6 || !d.Collection.Fields[0].Required || !reflect.DeepEqual(d.Collection.Fields[1].Options, []string{"A", "B"}) || tpl.Roles != nil || tpl.RecommendedSpace != "private" || len(d.Actions) != 1 || d.Actions["save"].Kind != ActionInsert || len(d.Actions["save"].Effects) != 0 || len(d.Integrations) != 0 || len(d.DataSources) != 0 {
		t.Fatalf("unexpected template: %+v", tpl)
	}
	if got, err := submissionForm(1, Collection{Fields: fields[6:]}); err != nil || got.Template != "" || got.Omitted != 5 {
		t.Fatalf("unsupported fields: %+v %v", got, err)
	}
	large := Collection{}
	for range MaxFields {
		large.Fields = append(large.Fields, Field{Type: TypeChoice})
	}
	if _, err := submissionForm(1, large); err != nil {
		t.Fatal(err)
	}
}

func TestSubmissionPreviewRequiresDesignAndExcludesPrivateContent(t *testing.T) {
	w := newWorld(t)
	a := w.sharedApp
	path := appPath(w.shared, a.ID, "/gallery-submission-preview")
	expect(t, w.bob.do(http.MethodGet, path, nil), http.StatusForbidden)
	expect(t, w.mallory.do(http.MethodGet, path, nil), http.StatusNotFound)
	w.e.addMember(w.owner, w.shared, w.mallory, access.RoleEditor)
	w.mustSetRoles(w.alice, w.shared, a, grant(w.mallory.id, access.AppUser), grant(w.alice.id, access.AppRoles...))
	expectForbidden(t, w.mallory.do(http.MethodGet, path, nil), "design")
	before := w.view(w.alice, w.shared, a)
	rec := w.alice.do(http.MethodGet, path, nil)
	expect(t, rec, http.StatusOK)
	got := decode[GallerySubmission](t, rec)
	for _, private := range []string{a.Name, "team-lunch", "Expense tracker", "Total spent", "add_expense", "item-description", "amount"} {
		if strings.Contains(got.Template, private) {
			t.Fatalf("leaked %q", private)
		}
	}
	if _, err := ParseTemplate([]byte(got.Template)); err != nil {
		t.Fatal(err)
	}
	if after := w.view(w.alice, w.shared, a); !reflect.DeepEqual(after, before) {
		t.Fatal("submission preview wrote to the source")
	}
}
