package agentpolicy

import (
	"context"
	"errors"
	"testing"
)

type recorded struct {
	workspace, user int64
	rule            Reason
}

type recorder struct {
	got []recorded
	err error
}

func (r *recorder) Denial(_ context.Context, workspace, user int64, rule Reason) error {
	r.got = append(r.got, recorded{workspace, user, rule})
	return r.err
}

func TestARefusedModelIsRecordedForTheUserAndAnAllowedOneIsNot(t *testing.T) {
	rec := &recorder{}
	svc := (&Service{}).WithRecorder(rec)
	deny := &admittingRecorder{fixed: fixed{decision: Decision{Reason: ReasonModel}}, Service: svc}
	if err := AdmitModel(t.Context(), deny, 7, 3, SourceServer, "acme", "x"); err == nil {
		t.Fatal("a denied model was admitted")
	}
	if len(rec.got) != 1 || rec.got[0] != (recorded{3, 7, ReasonModel}) {
		t.Fatalf("recorded %+v", rec.got)
	}
	if err := AdmitModel(t.Context(), deny, 0, 3, SourceServer, "acme", "x"); err == nil || len(rec.got) != 1 {
		t.Fatalf("a probe recorded a denial: %+v", rec.got)
	}
	allowed := &admittingRecorder{fixed: fixed{decision: Decision{Allowed: true}}, Service: svc}
	if err := AdmitModel(t.Context(), allowed, 7, 3, SourceServer, "acme", "x"); err != nil || len(rec.got) != 1 {
		t.Fatalf("an allowed model: %v, recorded %+v", err, rec.got)
	}
}

type admittingRecorder struct {
	fixed
	*Service
}

func (a *admittingRecorder) Admit(ctx context.Context, r Request) (Decision, error) {
	return a.fixed.Admit(ctx, r)
}

func TestProbeUsableModelNeverRecords(t *testing.T) {
	rec := &recorder{}
	deny := &admittingRecorder{fixed: fixed{decision: Decision{Reason: ReasonModel}}, Service: (&Service{}).WithRecorder(rec)}
	if err := ProbeUsableModel(t.Context(), deny, 7, 3, "acme", "x"); err == nil || len(rec.got) != 0 {
		t.Fatalf("probe = %v, recorded %+v", err, rec.got)
	}
}

func TestRefusedNeedsARecorderAUserAndAWorkspace(t *testing.T) {
	rec := &recorder{}
	svc := (&Service{}).WithRecorder(rec)
	svc.Refused(t.Context(), 0, 7, ReasonModel)
	svc.Refused(t.Context(), 3, 0, ReasonModel)
	(&Service{}).Refused(t.Context(), 3, 7, ReasonModel)
	Refused(t.Context(), &fixed{}, 3, 7, ReasonModel)
	Refused(t.Context(), nil, 3, 7, ReasonModel)
	if len(rec.got) != 0 {
		t.Fatalf("recorded %+v", rec.got)
	}
	Refused(t.Context(), svc, 3, 7, ReasonAllowAll)
	if len(rec.got) != 1 || rec.got[0] != (recorded{3, 7, ReasonAllowAll}) {
		t.Fatalf("recorded %+v", rec.got)
	}
}

func TestARecorderThatFailsNeverChangesTheRefusal(t *testing.T) {
	rec := &recorder{err: errors.New("disk full")}
	deny := &admittingRecorder{fixed: fixed{decision: Decision{Reason: ReasonModel}}, Service: (&Service{}).WithRecorder(rec)}
	denied, ok := AsDenied(AdmitModel(t.Context(), deny, 7, 3, SourceServer, "acme", "x"))
	if !ok || denied.Reason != ReasonModel || len(rec.got) != 1 {
		t.Fatalf("denied = %+v %v, recorded %+v", denied, ok, rec.got)
	}
}
