package serversettings

import "testing"

func TestAReceiptHoldsOnlyForTheOperatorTheSettingTheTwoValuesAndTheCountItWasIssuedFor(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	r := s.IssueReceipt(w.op, "audit_retention", "365", "30", 1234)
	if r.Setting != "audit_retention" || r.Count != 1234 || r.Receipt == "" {
		t.Fatalf("%+v", r)
	}
	if !s.ReceiptHolds(w.op, "audit_retention", "365", "30", r) {
		t.Fatal("a receipt didn't hold for what it was issued for")
	}
	if again := s.IssueReceipt(w.op, "audit_retention", "365", "30", 1234); again != r {
		t.Fatal("the same preview gave a different receipt")
	}
	invented := r
	invented.Count = 1235
	otherSetting := r
	otherSetting.Setting = "app_deleted_retention"
	negative := s.IssueReceipt(w.op, "audit_retention", "365", "30", -1)
	relabelled := r
	relabelled.Setting = "app_deleted_retention"
	trailing := r
	trailing.Receipt += "zz"
	for name, held := range map[string]bool{
		"a receipt relabelled and checked under the new label": s.ReceiptHolds(w.op, "app_deleted_retention", "365", "30", relabelled),
		"a valid receipt followed by bytes that aren't hex":    s.ReceiptHolds(w.op, "audit_retention", "365", "30", trailing),
		"an invented count":              s.ReceiptHolds(w.op, "audit_retention", "365", "30", invented),
		"another value":                  s.ReceiptHolds(w.op, "audit_retention", "365", "7", r),
		"a stale before-value":           s.ReceiptHolds(w.op, "audit_retention", "180", "30", r),
		"another operator":               s.ReceiptHolds(w.admin, "audit_retention", "365", "30", r),
		"another setting named":          s.ReceiptHolds(w.op, "app_deleted_retention", "365", "30", r),
		"another setting in the receipt": s.ReceiptHolds(w.op, "audit_retention", "365", "30", otherSetting),
		"a receipt that isn't hex":       s.ReceiptHolds(w.op, "audit_retention", "365", "30", Receipt{Setting: "audit_retention", Count: 1234, Receipt: "zz"}),
		"an empty receipt":               s.ReceiptHolds(w.op, "audit_retention", "365", "30", Receipt{Setting: "audit_retention", Count: 1234}),
		"a negative count":               s.ReceiptHolds(w.op, "audit_retention", "365", "30", negative),
		"another server":                 newWorld(t).production(host(t, nil, nil)).ReceiptHolds(w.op, "audit_retention", "365", "30", r),
		"values moved across the fields": s.ReceiptHolds(w.op, "audit_retention", "36", "530", r),
	} {
		if held {
			t.Errorf("a receipt held for %s", name)
		}
	}
}
