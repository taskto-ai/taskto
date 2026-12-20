package agenttools

import (
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
)

func (w *world) turnOf(workspace, user, conversation int64, asked ...Class) Caller {
	return Caller{Workspace: workspace, User: user, Conversation: conversation, CLITurn: true, TurnAsked: asked}
}

func (w *world) aliceTurn(asked ...Class) Caller {
	return w.turnOf(w.one, w.alice, w.aliceConv, asked...)
}

func TestNoToolOfAnApprovalClassRunsWithoutALiveApprovalOnACLITurn(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	ran := armProbes(w)
	checked := 0
	for _, class := range agentpolicy.ApprovableClasses() {
		policytest.PutApprovals(t, svc, w.one, w.alice, nil, []string{class}, "owner_may")
		for _, name := range toolNames(w) {
			toolClass, ok := ClassOf(SurfaceAgent, name)
			if !ok || string(toolClass) != class || noApproval(name) || !slices.Contains(ApprovalAsked(toolClass, true), name) {
				continue
			}
			caller := w.turnOf(w.one, w.alice, w.conversation(w.one, w.alice))
			before, rows := len(*ran), w.rows("")
			id := w.asked(caller, name, []byte(`{}`))
			if refused := refusalOf(t, w.invoke(caller, name, []byte(`{}`))); refused.Params["id"] != id || refused.Params["class"] != class {
				t.Fatalf("%s asked again: %v", name, refused.Params)
			}
			if len(*ran) != before {
				t.Fatalf("%s ran on a CLI turn under %s approval", name, class)
			}
			if got := w.rows(""); got != rows+1 {
				t.Fatalf("%s wrote %d rows, want its one question", name, got-rows)
			}
			w.answered(caller, id, false)
			checked++
		}
	}
	if checked < 40 {
		t.Fatalf("only %d tools were checked", checked)
	}
}

func TestApprovalAskedNamesExactlyTheToolsTheServerAsksAbout(t *testing.T) {
	for _, class := range agentpolicy.ApprovableClasses() {
		for _, name := range ApprovalAsked(Class(class), true) {
			if got, ok := ClassOf(SurfaceAgent, name); !ok || string(got) != class || noApproval(name) {
				t.Errorf("%s is listed under %s but is %s, exempt %v", name, class, got, noApproval(name))
			}
		}
	}
	for _, name := range []string{"ask_question", "request_secret", "list_spaces", "read_doc"} {
		for _, class := range agentpolicy.ApprovableClasses() {
			if slices.Contains(ApprovalAsked(Class(class), true), name) {
				t.Errorf("%s is listed as one the server asks about", name)
			}
		}
	}
	if !slices.Contains(ApprovalAsked(ClassWrite, false), "write_doc") || slices.Contains(ApprovalAsked(ClassBrowser, false), "browser_open") {
		t.Error("the list ignores whether the browser's tools are offered")
	}
	if !slices.Contains(ApprovalAsked(ClassBrowser, true), "browser_open") {
		t.Error("browser_open is not asked about when the browser is on")
	}
}

func TestAllowAllDoesNotSkipAMandatoryApprovalOnACLITurn(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	w.exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, w.aliceConv)
	w.asked(w.aliceTurn(), "create_board", w.boardArgs("Turn"))
	if ran.Load() != 0 {
		t.Fatal("allow_all ran a call of a mandatory class on a CLI turn")
	}

	policytest.PutApprovals(t, w.policy(), w.one, w.alice, nil, nil, "owner_may")
	if err := w.invoke(w.aliceTurn(), "create_board", w.boardArgs("Free")); err != nil || ran.Load() != 1 {
		t.Fatalf("a class that is not mandatory was asked: %v, ran %d", err, ran.Load())
	}
}

func TestACLITurnWhoseHookWasToldTheServerAsksStillAsksWhenThePolicyIsLifted(t *testing.T) {
	w := newWorld(t)
	ran := w.counting("create_board")
	args := w.boardArgs("Lifted")
	id := w.asked(w.aliceTurn(ClassWrite), "create_board", args)
	if ran.Load() != 0 || w.rows("pending") != 1 {
		t.Fatalf("ran %d, %d rows", ran.Load(), w.rows("pending"))
	}
	w.answered(w.aliceTurn(), id, true)
	if err := w.invoke(w.aliceTurn(ClassWrite), "create_board", args); err != nil || ran.Load() != 1 {
		t.Fatalf("the allowed call: %v, ran %d", err, ran.Load())
	}
	if err := w.invoke(w.aliceTurn(), "create_board", w.boardArgs("Never asked")); err != nil || ran.Load() != 2 {
		t.Fatalf("a turn the hook asked for itself was asked by the server: %v", err)
	}
	if w.rows("") != 1 {
		t.Fatalf("%d rows", w.rows(""))
	}
}

func TestACLITurnWhoseTokenNamesAClassNeverAsksAboutAnExemptTool(t *testing.T) {
	w := newWorld(t)
	for _, name := range []string{"ask_question", "request_secret"} {
		if class, _ := ClassOf(SurfaceAgent, name); class != ClassWrite {
			t.Fatalf("%s is %s, the test names the write class", name, class)
		}
		ran := w.counting(name)
		if err := w.invoke(w.aliceTurn(ClassWrite), name, []byte(`{}`)); err != nil || ran.Load() != 1 {
			t.Fatalf("%s on a turn whose token names its class: %v, ran %d", name, err, ran.Load())
		}
		if w.rows("") != 0 {
			t.Fatalf("%s left %d approval rows", name, w.rows(""))
		}
	}
}

func TestACLITurnAllowRunsExactlyOneCall(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	args := w.boardArgs("Once")
	id := w.allowed(w.aliceTurn(), "create_board", args)
	if err := w.invoke(w.aliceTurn(), "create_board", args); err != nil || ran.Load() != 1 {
		t.Fatalf("the allowed retry: %v, ran %d", err, ran.Load())
	}
	if again := w.asked(w.aliceTurn(), "create_board", args); again == id || ran.Load() != 1 {
		t.Fatalf("a second identical call reused %s, ran %d", id, ran.Load())
	}
}

func TestACLITurnNeverGrantsWhatThePolicyDenies(t *testing.T) {
	w := newWorld(t)
	ran := w.counting("create_board")
	policytest.PutApprovals(t, w.policy(), w.one, w.alice, []string{"write"}, []string{"write"}, "owner_may")
	refusedCoded(t, w.invoke(w.aliceTurn(ClassWrite), "create_board", w.boardArgs("Denied")), http.StatusForbidden, apierr.CodeAgentToolDenied)
	if w.rows("") != 0 || ran.Load() != 0 {
		t.Fatalf("a denied class left %d rows and ran %d calls", w.rows(""), ran.Load())
	}
}

func TestACLITurnOnlyAsksTheOwnerOfAnInteractiveChat(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	policytest.PutApprovals(t, w.policy(), w.two, w.alice, nil, []string{"write"}, "owner_may")
	ran := w.counting("create_board")
	args := w.boardArgs("Mine")
	routine := w.insert(`INSERT INTO conversations (workspace_id, owner_id, agent_id, origin_kind, origin) VALUES (?, ?, 777002, 'routine', 'routine-run:2') RETURNING id`, w.one, w.alice)
	callers := map[string]Caller{
		"another member in the owner's conversation": w.turnOf(w.one, w.bob, w.aliceConv),
		"the owner in another workspace":             w.turnOf(w.two, w.alice, w.aliceConv),
		"a routine's conversation":                   w.turnOf(w.one, w.alice, routine),
		"no conversation":                            w.turnOf(w.one, w.alice, 0),
	}
	for name, caller := range callers {
		if refused := refusalOf(t, w.invoke(caller, "create_board", args)); refused.Code != apierr.CodeAgentApprovalUnavailable {
			t.Errorf("%s = %d %s", name, refused.Status, refused.Code)
		}
	}
	if ran.Load() != 0 || w.rows("") != 0 {
		t.Fatalf("a caller who is not the owner's chat ran %d calls and wrote %d rows", ran.Load(), w.rows(""))
	}
}

func TestAnApprovalHeldBySomeoneElseOnlyCountsOnAComputer(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	args := w.boardArgs("Held")
	for name, caller := range map[string]Caller{
		"a chat":                     {Workspace: w.one, User: w.alice, Conversation: w.aliceConv, Chat: true, Approved: true},
		"a CLI turn":                 {Workspace: w.one, User: w.alice, Conversation: w.aliceConv, CLITurn: true, Approved: true},
		"an access token":            {Workspace: w.one, User: w.alice, Token: "token", Approved: true},
		"a computer without its own": {Workspace: w.one, User: w.alice, Conversation: w.aliceConv, OnComputer: true, Computer: 1},
	} {
		refused := refusalOf(t, w.invoke(caller, "create_board", args))
		if refused.Code != apierr.CodeAgentToolApproval && refused.Code != apierr.CodeAgentApprovalUnavailable {
			t.Errorf("%s = %d %s", name, refused.Status, refused.Code)
		}
	}
	if ran.Load() != 0 {
		t.Fatalf("%d calls ran on an approval that was not theirs", ran.Load())
	}
	held := Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv, OnComputer: true, Computer: 1, Approved: true}
	if err := w.invoke(held, "create_board", args); err != nil || ran.Load() != 1 {
		t.Fatalf("a computer's claimed approval: %v, ran %d", err, ran.Load())
	}
	if w.rows("") != 1 {
		t.Fatalf("%d rows", w.rows(""))
	}
}
