package routines

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
)

var _ runtimeSwitch = (*conversations.Service)(nil)

type offering struct {
	mu      sync.Mutex
	choices []providers.Choice
	err     error
	asked   [][2]int64
}

func (o *offering) list(_ context.Context, workspace, user int64) ([]providers.Choice, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked = append(o.asked, [2]int64{workspace, user})
	return o.choices, o.err
}

func (o *offering) set(choices ...providers.Choice) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.choices = choices
}

func choice(provider string, scope providers.Scope, models ...string) providers.Choice {
	c := providers.Choice{Provider: provider, Name: provider, Scope: scope, Models: []providers.ModelChoice{}}
	for _, m := range models {
		c.Models = append(c.Models, providers.ModelChoice{ID: m, Name: m})
	}
	return c
}

func (w *runWorld) offer(choices ...providers.Choice) *offering {
	o := &offering{choices: choices}
	w.svc.SetModels(o.list)
	return o
}

func (w *runWorld) workspaceChoice(models ...string) providers.Choice {
	return choice("ws"+itoa(w.ws)+"-shared", providers.ScopeWorkspace, models...)
}

func (w *runWorld) userChoice(user int64, models ...string) providers.Choice {
	return choice("u"+itoa(user)+"-mine", providers.ScopeUser, models...)
}

func (w *runWorld) createWith(user int64, title string, model Model) Routine {
	w.t.Helper()
	in := input(title)
	in.Model = model
	r, err := w.svc.Create(context.Background(), w.ws, user, in)
	if err != nil {
		w.t.Fatalf("create %s: %v", title, err)
	}
	return r
}

func (w *runWorld) wantNoSubmission(r Routine, want apierr.Code) {
	w.t.Helper()
	if len(w.st.starts) != 0 || w.st.submitted != 0 || len(w.st.made) != 0 {
		w.t.Fatalf("the runtime was asked: starts=%+v submitted=%d", w.st.starts, w.st.submitted)
	}
	run := w.onlyRun(r.ID)
	if run.state != RunFailed || apierr.Code(run.code) != want || run.conversation != nil || run.finished == nil {
		w.t.Fatalf("run = %+v, want failed with %s", run, want)
	}
	if n := w.countJobs(KindFinish); n != 0 {
		w.t.Fatalf("%d finish jobs for a run that never started", n)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" || j.State != schedule.StatePending {
		w.t.Fatalf("the next time is not still scheduled: %+v", j)
	}
}

func (w *runWorld) wantModel(model agentrt.ModelRef) {
	w.t.Helper()
	if len(w.st.starts) != 1 || w.st.submitted != 1 {
		w.t.Fatalf("starts=%d submitted=%d, want one", len(w.st.starts), w.st.submitted)
	}
	if got := w.st.starts[0].Model; got != model {
		w.t.Fatalf("model = %+v, want %+v", got, model)
	}
}

func TestARoutineWithoutAModelRunsOnTheOnlyNonCLIModelOfTheWorkspace(t *testing.T) {
	w := newRunWorld(t)
	o := w.offer(w.workspaceChoice("big", "small"))
	r := w.create(w.ann, "Workspace only")
	w.at(firstDue)
	w.runDue()
	w.wantModel(agentrt.ModelRef{Provider: "ws" + itoa(w.ws) + "-shared", ModelID: "big"})
	if run := w.onlyRun(r.ID); run.state != RunRunning || run.conversation == nil {
		t.Fatalf("run = %+v", run)
	}
	if len(o.asked) != 1 || o.asked[0] != [2]int64{w.ws, w.ann} {
		t.Fatalf("the models were read for %v, want the owner %d in workspace %d", o.asked, w.ann, w.ws)
	}
}

func TestARoutineWithoutAModelNeverRunsOnACLIAgentWhenOnlyCLIOnesAreOffered(t *testing.T) {
	w := newRunWorld(t)
	w.offer(
		choice("cli-claude", providers.ScopeCLI, "default", "opus"),
		choice("cli-opencode", providers.ScopeInstance, "default"),
	)
	r := w.create(w.ann, "CLI only")
	w.at(firstDue)
	w.runDue()
	w.wantNoSubmission(r, apierr.CodeRoutineNoModel)
}

func TestARoutineWithoutAModelSkipsCLIAgentsForTheNonCLIModelBehindThem(t *testing.T) {
	for name, offered := range map[string]func(w *runWorld) []providers.Choice{
		"cli first then workspace": func(w *runWorld) []providers.Choice {
			return []providers.Choice{choice("cli-claude", providers.ScopeCLI, "default"), w.workspaceChoice("big")}
		},
		"instance cli then own": func(w *runWorld) []providers.Choice {
			return []providers.Choice{choice("cli-codex", providers.ScopeInstance, "default"), w.userChoice(w.ann, "mine")}
		},
		"their computer then workspace": func(w *runWorld) []providers.Choice {
			return []providers.Choice{choice(providers.ComputerProvider(w.ann, 9), providers.ScopeComputer, "qwen"), w.workspaceChoice("big")}
		},
		"cli with no model then workspace": func(w *runWorld) []providers.Choice {
			return []providers.Choice{choice("cli-grok", providers.ScopeCLI), choice("ws"+itoa(w.ws)+"-empty", providers.ScopeWorkspace), w.workspaceChoice("big")}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRunWorld(t)
			choices := offered(w)
			w.offer(choices...)
			w.create(w.ann, "Mixed")
			w.at(firstDue)
			w.runDue()
			last := choices[len(choices)-1]
			w.wantModel(agentrt.ModelRef{Provider: last.Provider, ModelID: last.Models[0].ID})
			if strings.HasPrefix(w.st.starts[0].Model.Provider, providers.CLIProviderPrefix) {
				t.Fatalf("a CLI agent was chosen: %+v", w.st.starts[0].Model)
			}
		})
	}
}

func TestARoutineWithoutAModelPrefersTheFirstNonCLIChoiceOfTheList(t *testing.T) {
	w := newRunWorld(t)
	w.offer(choice("acme", providers.ScopeInstance, "inst"), w.workspaceChoice("big"), w.userChoice(w.ann, "mine"))
	w.create(w.ann, "Order")
	w.at(firstDue)
	w.runDue()
	w.wantModel(agentrt.ModelRef{Provider: "acme", ModelID: "inst"})
}

func TestARoutineWithoutAModelAndNoProviderFailsWithAFixItCodeAndSchedulesTheNextTime(t *testing.T) {
	for name, offered := range map[string][]providers.Choice{
		"nothing offered": nil,
		"no models":       {choice("ws1-empty", providers.ScopeWorkspace)},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRunWorld(t)
			w.offer(offered...)
			r := w.create(w.ann, "Nothing")
			w.at(firstDue)
			w.runDue()
			w.wantNoSubmission(r, apierr.CodeRoutineNoModel)
		})
	}
}

func TestARoutineWithoutAModelFailsWithAFixItCodeWhenTheModelsCannotBeListedAtAll(t *testing.T) {
	w := newRunWorld(t)
	w.svc.SetModels(nil)
	r := w.create(w.ann, "No list")
	w.at(firstDue)
	w.runDue()
	w.wantNoSubmission(r, apierr.CodeRoutineNoModel)
}

func TestARoutineWithoutAModelRecordsTheAgentAsUnavailableWhenTheRuntimeIsOffAndNoRunStartedYet(t *testing.T) {
	for name, offered := range map[string][]providers.Choice{
		"nothing offered": nil,
		"only a cli":      {choice("cli-claude", providers.ScopeCLI, "default")},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRunWorld(t)
			w.offer(offered...)
			w.st.off = true
			r := w.create(w.ann, "Off")
			w.at(firstDue)
			w.runDue()
			w.wantNoSubmission(r, apierr.CodeRoutineAgentUnavailable)
		})
	}
}

func TestAFailureToListTheModelsMakesNoRunFailureAndNoSubmissionAndIsTriedAgain(t *testing.T) {
	w := newRunWorld(t)
	o := w.offer()
	o.err = errors.New("the database is busy")
	r := w.create(w.ann, "Busy")
	w.at(firstDue)
	w.runDue()
	if len(w.st.starts) != 0 || w.st.submitted != 0 {
		t.Fatalf("the runtime was asked: %+v", w.st.starts)
	}
	if run := w.onlyRun(r.ID); run.state != RunStarting || run.finished != nil {
		t.Fatalf("run = %+v", run)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" || j.State != schedule.StatePending {
		t.Fatalf("the next time is not scheduled although the models could not be listed: %+v", j)
	}
	if n := w.countJobs(KindFinish); n != 1 {
		t.Fatalf("%d finish jobs follow the run, want 1", n)
	}
	o.err = nil
	o.set(w.workspaceChoice("big"))
	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	w.wantModel(agentrt.ModelRef{Provider: "ws" + itoa(w.ws) + "-shared", ModelID: "big"})
	if run := w.onlyRun(r.ID); run.state != RunRunning {
		t.Fatalf("run = %+v", run)
	}
}

func TestAnExplicitCLIModelIsRefusedEvenWhenTheListOffersCLIAndNonCLIModels(t *testing.T) {
	w := newRunWorld(t)
	w.offer(choice("cli-claude", providers.ScopeCLI, "default"), w.workspaceChoice("big"))
	r := w.create(w.ann, "Explicit CLI")
	w.exec(`UPDATE routines SET provider = 'cli-claude', model_id = 'default' WHERE id = ?`, r.ID)
	w.at(firstDue)
	w.runDue()
	w.wantNoSubmission(r, apierr.CodeRoutineModelCLI)
}

func TestAnExplicitNonCLIModelRunsUnchangedWhateverTheListOffers(t *testing.T) {
	w := newRunWorld(t)
	w.offer(choice("cli-claude", providers.ScopeCLI, "default"))
	mine := Model{Provider: "ws" + itoa(w.ws) + "-shared", ModelID: "chosen"}
	r := w.createWith(w.ann, "Explicit", mine)
	w.at(firstDue)
	w.runDue()
	w.wantModel(agentrt.ModelRef{Provider: mine.Provider, ModelID: mine.ModelID})
	if run := w.onlyRun(r.ID); run.state != RunRunning {
		t.Fatalf("run = %+v", run)
	}
}

func TestAnExplicitModelIsNotReplacedByTheDefaultAndNeedsNoModelsList(t *testing.T) {
	w := newRunWorld(t)
	w.svc.SetModels(nil)
	mine := Model{Provider: "u" + itoa(w.ann) + "-mine", ModelID: "own"}
	w.createWith(w.ann, "Own", mine)
	w.at(firstDue)
	w.runDue()
	w.wantModel(agentrt.ModelRef{Provider: mine.Provider, ModelID: mine.ModelID})
}

func TestARoutinesModelIsTheOwnersAndNeverAnotherMembers(t *testing.T) {
	w := newRunWorld(t)
	seen := map[int64]providers.Choice{
		w.ann: w.userChoice(w.ann, "ann-model"),
		w.bob: w.userChoice(w.bob, "bob-model"),
	}
	w.svc.SetModels(func(_ context.Context, _, user int64) ([]providers.Choice, error) {
		return []providers.Choice{seen[user]}, nil
	})
	w.create(w.ann, "Ann's")
	w.create(w.bob, "Bob's")
	w.at(firstDue)
	w.runDue()
	if len(w.st.starts) != 2 {
		t.Fatalf("starts = %d", len(w.st.starts))
	}
	for _, st := range w.st.starts {
		want := seen[st.User]
		if st.Model.Provider != want.Provider || st.Model.ModelID != want.Models[0].ID {
			t.Fatalf("user %d ran on %+v, want %s", st.User, st.Model, want.Provider)
		}
	}
}

func TestAManualRunWithoutAModelFollowsTheSameRule(t *testing.T) {
	w := newRunWorld(t)
	w.offer(choice("cli-claude", providers.ScopeCLI, "default"))
	r := w.create(w.ann, "Manual")
	if _, err := w.svc.RunNow(context.Background(), w.ws, w.ann, r.ID); err != nil {
		t.Fatal(err)
	}
	w.at("2026-12-01T06:00:01Z")
	w.runDue()
	if len(w.st.starts) != 0 || w.st.submitted != 0 {
		t.Fatalf("the runtime was asked: %+v", w.st.starts)
	}
	run := w.onlyRun(r.ID)
	if run.state != RunFailed || run.code != string(apierr.CodeRoutineNoModel) {
		t.Fatalf("run = %+v", run)
	}

	w.offer(w.workspaceChoice("big"))
	w.at("2026-12-01T06:02:00Z")
	if _, err := w.svc.RunNow(context.Background(), w.ws, w.ann, r.ID); err != nil {
		t.Fatal(err)
	}
	w.at("2026-12-01T06:02:01Z")
	w.runDue()
	w.wantModel(agentrt.ModelRef{Provider: "ws" + itoa(w.ws) + "-shared", ModelID: "big"})
}

func TestARoutineStoredWithoutAModelKeepsItsScheduleAndResolvesAtRunTime(t *testing.T) {
	w := newRunWorld(t)
	o := w.offer()
	r := w.create(w.ann, "Stored empty")
	if got, err := w.svc.Get(context.Background(), w.ws, w.ann, r.ID); err != nil || got.Model != (Model{}) {
		t.Fatalf("the stored model = %+v, %v", got.Model, err)
	}
	w.at(firstDue)
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineNoModel) {
		t.Fatalf("run = %+v", run)
	}
	if got, err := w.svc.Get(context.Background(), w.ws, w.ann, r.ID); err != nil || got.Model != (Model{}) || got.PausedAt != nil {
		t.Fatalf("the routine was changed: %+v, %v", got, err)
	}

	o.set(w.workspaceChoice("big"))
	w.at("2026-12-02T11:00:00Z")
	w.runDue()
	if len(w.st.starts) != 1 || w.runCount(r.ID) != 2 {
		t.Fatalf("starts=%d runs=%d", len(w.st.starts), w.runCount(r.ID))
	}
	w.wantModelOf(w.st.starts[0], agentrt.ModelRef{Provider: "ws" + itoa(w.ws) + "-shared", ModelID: "big"})
}

func (w *runWorld) wantModelOf(st conversations.Start, model agentrt.ModelRef) {
	w.t.Helper()
	if st.Model != model {
		w.t.Fatalf("model = %+v, want %+v", st.Model, model)
	}
}

func TestARecoveryAfterTheRuntimeWasDownUsesTheModelOfNowAndFailsWithNoSubmissionWhenNoneIsLeft(t *testing.T) {
	w := newRunWorld(t)
	o := w.offer(w.workspaceChoice("big"))
	r := w.create(w.ann, "Recovered")
	w.st.startErr = conversations.ErrRuntimeDown
	w.at(firstDue)
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunStarting {
		t.Fatalf("run = %+v", run)
	}
	asked := len(w.st.starts)

	o.set(choice("cli-claude", providers.ScopeCLI, "default"))
	w.st.startErr = nil
	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	if len(w.st.starts) != asked || w.st.submitted != 0 || len(w.st.made) != 0 {
		t.Fatalf("the runtime was asked again: starts=%d submitted=%d", len(w.st.starts), w.st.submitted)
	}
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineNoModel) {
		t.Fatalf("run = %+v", run)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" || j.State != schedule.StatePending {
		t.Fatalf("next = %+v", j)
	}
}

func TestARecoveryWithAnotherModelKeepsTheOriginAndMakesOneConversationAndOneTurn(t *testing.T) {
	w := newRunWorld(t)
	o := w.offer(w.workspaceChoice("big"))
	r := w.create(w.ann, "Changed")
	w.st.startErr = conversations.ErrRuntimeDown
	w.at(firstDue)
	w.runDue()

	o.set(choice("cli-claude", providers.ScopeCLI, "default"), w.userChoice(w.ann, "own"))
	w.st.startErr = nil
	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	if len(w.st.starts) != 2 || w.st.submitted != 1 || len(w.st.made) != 1 {
		t.Fatalf("starts=%d submitted=%d conversations=%d", len(w.st.starts), w.st.submitted, len(w.st.made))
	}
	if w.st.starts[0].Origin != w.st.starts[1].Origin || w.st.starts[0].Origin.Key != "routine-run:"+itoa(w.onlyRun(r.ID).id) {
		t.Fatalf("origins differ: %+v, %+v", w.st.starts[0].Origin, w.st.starts[1].Origin)
	}
	if got := w.st.starts[1].Model; got != (agentrt.ModelRef{Provider: "u" + itoa(w.ann) + "-mine", ModelID: "own"}) {
		t.Fatalf("the retry's model = %+v", got)
	}
	if run := w.onlyRun(r.ID); run.state != RunRunning || run.conversation == nil {
		t.Fatalf("run = %+v", run)
	}
}

func TestARecoveryOfARunWhoseTurnWasAlreadySentReusesItEvenWhenNoModelIsLeft(t *testing.T) {
	w := newRunWorld(t)
	o := w.offer(w.workspaceChoice("big"))
	r := w.create(w.ann, "Sent")
	w.at(firstDue)
	w.st.crashAfterStart = true
	w.runDueCrashing()
	if run := w.onlyRun(r.ID); run.state != RunStarting || run.conversation != nil {
		t.Fatalf("after the crash: %+v", run)
	}
	first := w.st.starts[0]

	o.set(choice("cli-claude", providers.ScopeCLI, "default"))
	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	if w.st.submitted != 1 || len(w.st.made) != 1 {
		t.Fatalf("submitted=%d conversations=%d", w.st.submitted, len(w.st.made))
	}
	if len(w.st.starts) != 2 || w.st.starts[1].Origin != first.Origin {
		t.Fatalf("starts = %+v", w.st.starts)
	}
	if got := w.st.starts[1].Model; strings.HasPrefix(got.Provider, providers.CLIProviderPrefix) {
		t.Fatalf("a CLI model was sent: %+v", got)
	}
	run := w.onlyRun(r.ID)
	if run.state != RunRunning || run.conversation == nil {
		t.Fatalf("run = %+v", run)
	}
	if n := w.countJobs(KindRun); n != 1 {
		t.Fatalf("%d run jobs", n)
	}
}

func TestACLIModelOfARunThatAlreadyHasItsConversationIsStillRefused(t *testing.T) {
	w := newRunWorld(t)
	w.offer(w.workspaceChoice("big"))
	r := w.create(w.ann, "Became CLI")
	w.at(firstDue)
	w.st.crashAfterStart = true
	w.runDueCrashing()
	w.exec(`UPDATE routines SET provider = 'cli-claude', model_id = 'default' WHERE id = ?`, r.ID)
	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	if len(w.st.starts) != 1 || w.st.submitted != 1 {
		t.Fatalf("starts=%d submitted=%d", len(w.st.starts), w.st.submitted)
	}
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineModelCLI) {
		t.Fatalf("run = %+v", run)
	}
}
