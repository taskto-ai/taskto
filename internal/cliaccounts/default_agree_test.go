//go:build unix

package cliaccounts

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/serverkey"
)

type startEnv struct {
	openCodeTurns
	list  *providers.Service
	convs *conversations.Service
	rt    *scriptedRuntime
	team  string
}

func newStartEnv(t *testing.T) *startEnv {
	t.Helper()
	s := &startEnv{openCodeTurns: newOpenCodeTurnEnv(t), rt: &scriptedRuntime{models: map[int64]agentrt.ModelRef{}}}
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := providers.NewStore(s.db, key)
	feed, err := providers.NewFeed(store, providers.FeedConfig{Dir: filepath.Join(t.TempDir(), "agent"), CLI: []providers.CLIProvider{
		{CLI: string(cliworker.OpenCode), Name: "OpenCode", Models: everyModel},
		{CLI: string(cliworker.Claude), Name: "Claude Code", Models: everyModel},
	}})
	if err != nil {
		t.Fatal(err)
	}
	policy := agentpolicy.New(s.db)
	s.list = providers.New(store, feed)
	s.list.SetReadiness(s.svc.Readiness)
	s.list.SetFilter(func(ctx context.Context, workspace, user int64, choices []providers.Choice) ([]providers.Choice, error) {
		allowed, err := agentpolicy.PermitChoices(ctx, policy, workspace, choices)
		if err != nil {
			return nil, err
		}
		return s.svc.PermitChoices(ctx, workspace, user, allowed)
	})
	s.convs = conversations.New(s.db, func(context.Context) (conversations.Runtime, error) { return keyedRuntime{s.rt}, nil })
	t.Cleanup(func() { _ = s.convs.Close(context.Background()) })
	s.convs.SetPolicy(policy)
	s.convs.SetAccountSelector(s.svc)
	s.convs.SetContinueModels(func(ctx context.Context, p conversations.Principal, stop func(providers.Choice) bool) ([]providers.Choice, error) {
		all, err := s.list.Choices(ctx, p.Workspace, p.User)
		if err != nil {
			return nil, err
		}
		return s.svc.RunnableChoices(ctx, p, all, stop)
	})
	s.team = fmt.Sprintf("ws%d-team", s.ws)
	return s
}

func (s *startEnv) connectTeam() {
	s.t.Helper()
	if _, err := s.db.Exec(`INSERT INTO provider_accounts (workspace_id, name, display_name, kind, base_url, models)
		VALUES (?, 'team', 'Team', 'openai-compatible', 'https://models.example.com/v1', '[{"id":"small"}]')`, s.ws); err != nil {
		s.t.Fatal(err)
	}
}

func (s *startEnv) startsOn(key string) string {
	s.t.Helper()
	reply, err := s.list.Models(s.t.Context(), s.ws, s.other.id)
	if err != nil {
		s.t.Fatal(err)
	}
	listed := ""
	if reply.Default != nil {
		listed = reply.Default.Provider
	}
	prefs, err := s.convs.ChatPreferences(s.t.Context(), s.ws, s.other.id)
	if err != nil {
		s.t.Fatal(err)
	}
	shown := ""
	if prefs.Effective.Model != nil {
		shown = prefs.Effective.Model.Provider
	}
	before := s.rt.made()
	_, err = s.convs.Start(s.t.Context(), conversations.Start{Workspace: s.ws, User: s.other.id, Origin: conversations.Origin{Kind: "app", Key: "app:" + key}, Title: "T", Prompt: "go"})
	started := ""
	if _, denied := agentpolicy.AsDenied(err); err != nil && !denied {
		s.t.Fatal(err)
	} else if denied && s.rt.made() != before {
		s.t.Fatal("a refused start made a conversation")
	} else if !denied {
		started = s.rt.models[int64(9000+s.rt.made())].Provider
	}
	if listed != started || shown != started {
		s.t.Fatalf("%s: the model list says %q, the chat box %q and a chat starts on %q", key, listed, shown, started)
	}
	return started
}

func TestTheModelListTheChatBoxAndANewChatAgreeOnTheDefault(t *testing.T) {
	s := newStartEnv(t)
	const free, claude = "cli-opencode", "cli-claude"
	for _, c := range []struct {
		name    string
		allowed []string
		logins  bool
		want    string
	}{
		{"nothing refused", nil, false, s.team},
		{"only the free models named", []string{free + "/default"}, false, free},
		{"the free models and the service named", []string{free + "/default", s.team + "/small"}, false, s.team},
		{"only the service named", []string{s.team + "/small"}, false, s.team},
		{"neither named", []string{"gateway/large"}, false, ""},
		{"sign-ins denied", nil, true, s.team},
		{"only the free models named and sign-ins denied", []string{free + "/default"}, true, ""},
	} {
		if c.name == "nothing refused" {
			if got := s.startsOn("nothing connected"); got != free {
				t.Fatalf("with nothing connected chats start on %q", got)
			}
			s.connectTeam()
		}
		s.policy(s.ws, func(u *agentpolicy.Update) { u.AllowedModels, u.DenyPersonalCLILogins = &c.allowed, &c.logins })
		if got := s.startsOn(c.name); got != c.want {
			t.Errorf("%s: chats start on %q, want %q", c.name, got, c.want)
		}
		reach, err := s.list.Reach(t.Context(), s.ws, s.other.id)
		if err != nil || (reach == providers.ReachFreeModels) != (c.want == free) {
			t.Errorf("%s: reach = %s, %v", c.name, reach, err)
		}
	}

	s.owner.addShared(s.ws, cliworker.Claude, "")
	s.policy(s.ws, func(u *agentpolicy.Update) {
		off := false
		u.AllowedModels, u.DenyPersonalCLILogins = &[]string{}, &off
	})
	if got := s.startsOn("shared account"); got != claude {
		t.Errorf("with a shared account chats start on %q", got)
	}
	s.policy(s.ws, allowModels(free+"/default"))
	if got := s.startsOn("shared account refused"); got != free {
		t.Errorf("with the shared account refused and the free models named chats start on %q", got)
	}
}
