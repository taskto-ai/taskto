//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/toolapproval"
	"taskto.ai/taskto/internal/toolapproval/toolapprovaltest"
)

func TestTheNodePathHashesAFixedCallAsItDidBeforeTheMove(t *testing.T) {
	for _, tc := range []struct{ name, args, want string }{
		{"write_doc", `{"a":1,"b":{"c":2}}`, "a2c6af536e058a9c1919274077dc24fdf76815c562c5a827ea58e856c9e08de2"},
		{"write_doc", `{"content":"x","path":"a.md","space_id":3}`, "c35e64b4ab1199ed6c57e4143105c1ed5d496c942b222b4f8d428e75c0734562"},
		{"delete_doc", `{}`, "ebb47e9793c3ba2995759deb0b5b7e6eb6c182c50fc7da1f03ee1ab4361c6753"},
	} {
		if got := approvalHash(tc.name, json.RawMessage(tc.args)); got != tc.want {
			t.Errorf("%s %s: %s, want %s", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestTheSummaryShowsEveryTargetWholeOrAsksNothing(t *testing.T) {
	c := newComputerTools(t)
	store := toolapproval.NewStore(c.db, nil)
	for _, tc := range toolapprovaltest.WholeCases() {
		raw, _ := json.Marshal(tc.Args)
		object, _ := argumentObject(raw)
		_, nodeShown := approvalSummary(object, hexOf(64, "a"))
		_, err := store.Ask(context.Background(), toolapproval.Call{
			Workspace: c.ws, User: c.owner.id, Conversation: c.conv, Tool: "write_doc", Class: "write", Args: raw,
		})
		storeShown := !errors.Is(err, toolapproval.ErrShape)
		if err != nil && storeShown {
			t.Fatalf("%s: %v", tc.Name, err)
		}
		if nodeShown != tc.Shown || storeShown != tc.Shown {
			t.Errorf("%s: the node path shows %v, the store shows %v, want %v", tc.Name, nodeShown, storeShown, tc.Shown)
		}
	}
}
