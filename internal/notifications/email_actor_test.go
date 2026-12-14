package notifications_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
)

type actorMail struct {
	kind                 string
	subjectEN, subjectPT string
	titleEN, titlePT     string
}

func (w *world) conversationMentionBy(by *user) {
	w.t.Helper()
	w.svc.SetConversations(conversations.New(w.db, nil))
	var conv int64
	if err := w.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 42, 'Plan') RETURNING id`, w.ws, w.owner.id).Scan(&conv); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, conv, w.bob.id, w.owner.id); err != nil {
		w.t.Fatal(err)
	}
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := notifications.Add(context.Background(), tx, notifications.Notice{UserID: w.bob.id, WorkspaceID: w.ws, Kind: notifications.KindConversationMention,
		Ref: notifications.Ref{Conversation: conv, ConversationRuntime: 42, User: by.id}, DedupeKey: "msg:42"}); err != nil {
		w.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) addToSpace(u *user) {
	w.t.Helper()
	expect(w.t, w.owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members", w.ws, w.space.ID),
		map[string]any{"user_id": u.id, "role": access.RoleEditor}), http.StatusNoContent)
}

func (w *world) cardBy(by *user, assignee *user) int64 {
	w.t.Helper()
	card := boards.NewCard{Title: "Paint the fence"}
	if assignee != nil {
		card.Assignee = &boards.Assignee{Kind: boards.AssignUser, ID: assignee.id}
	}
	c, err := w.cards.CreateCard(context.Background(), boards.Actor{UserID: by.id}, w.space.ID, w.board, card)
	if err != nil {
		w.t.Fatal(err)
	}
	return c.ID
}

func (w *world) actedBy(kind string, by *user) {
	w.t.Helper()
	switch kind {
	case notifications.KindCardAssigned:
		w.cardBy(by, w.bob)
	case notifications.KindCardComment:
		w.comment(by, w.cardBy(w.owner, w.bob), "Plain words about the paint")
	case notifications.KindCardMention:
		w.comment(by, w.cardBy(w.owner, nil), "Plain words about the paint "+mention("Bob", w.bob))
	case notifications.KindConversationMention:
		w.conversationMentionBy(by)
	default:
		w.t.Fatalf("no producer for %s", kind)
	}
}

var actorMails = []actorMail{
	{kind: notifications.KindCardAssigned,
		subjectEN: "A card was assigned to you", subjectPT: "Um cartão foi atribuído a você",
		titleEN: "%s assigned a card to you", titlePT: "%s atribuiu um cartão a você"},
	{kind: notifications.KindCardComment,
		subjectEN: "A card of yours has a new comment", subjectPT: "Um cartão seu tem um novo comentário",
		titleEN: "%s commented on a card of yours", titlePT: "%s comentou em um cartão seu"},
	{kind: notifications.KindCardMention,
		subjectEN: "You were mentioned in a comment", subjectPT: "Você foi mencionado em um comentário",
		titleEN: "%s mentioned you in a comment", titlePT: "%s mencionou você em um comentário"},
	{kind: notifications.KindConversationMention,
		subjectEN: "You were mentioned in a conversation", subjectPT: "Você foi mencionado em uma conversa",
		titleEN: "%s mentioned you in a conversation", titlePT: "%s mencionou você em uma conversa"},
}

func TestTheTitleNamesWhoActedAndTheSubjectStaysAsItWas(t *testing.T) {
	for _, tc := range actorMails {
		for _, locale := range []string{"en", "pt-BR"} {
			t.Run(tc.kind+" "+locale, func(t *testing.T) {
				w := newMailWorld(t)
				w.choose(w.bob, map[string]any{"kinds": map[string]string{tc.kind: "instant"}})
				if _, err := w.db.Exec(`UPDATE users SET locale = ? WHERE id = ?`, locale, w.bob.id); err != nil {
					t.Fatal(err)
				}
				w.actedBy(tc.kind, w.owner)
				w.svc.DrainEmailOnce(context.Background())
				msgs := w.box.messages()
				if len(msgs) != 1 {
					t.Fatalf("mails = %+v", msgs)
				}
				subject, title := tc.subjectEN, fmt.Sprintf(tc.titleEN, "Owner")
				if locale == "pt-BR" {
					subject, title = tc.subjectPT, fmt.Sprintf(tc.titlePT, "Owner")
				}
				if msgs[0].Subject != subject {
					t.Fatalf("subject %q, want %q", msgs[0].Subject, subject)
				}
				if !strings.HasPrefix(msgs[0].Text, title+"\n\n") || !strings.Contains(msgs[0].HTML, ">"+title+"</h1>") {
					t.Fatalf("the title isn't %q: %q", title, msgs[0].Text)
				}
				all := msgs[0].Subject + msgs[0].Text + msgs[0].HTML
				for _, leak := range []string{"Paint", "fence", "paint", "Plain words", "Plan", "Bob", "Mallory", "Team", "Work"} {
					if strings.Contains(all, leak) {
						t.Fatalf("the mail says %q: %s", leak, all)
					}
				}
			})
		}
	}
}

func TestAnActorWhoLeftTheWorkspaceReadsAsSomeone(t *testing.T) {
	for _, tc := range actorMails {
		for _, locale := range []string{"en", "pt-BR"} {
			t.Run(tc.kind+" "+locale, func(t *testing.T) {
				w := newMailWorld(t)
				w.addToSpace(w.mallory)
				w.choose(w.bob, map[string]any{"kinds": map[string]string{tc.kind: "instant"}})
				if _, err := w.db.Exec(`UPDATE users SET locale = ? WHERE id = ?`, locale, w.bob.id); err != nil {
					t.Fatal(err)
				}
				w.actedBy(tc.kind, w.mallory)
				if _, err := w.db.Exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.mallory.id); err != nil {
					t.Fatal(err)
				}
				w.svc.DrainEmailOnce(context.Background())
				msgs := w.box.messages()
				if len(msgs) != 1 {
					t.Fatalf("mails = %+v", msgs)
				}
				someone, title := "Someone", tc.titleEN
				if locale == "pt-BR" {
					someone, title = "Alguém", tc.titlePT
				}
				want := fmt.Sprintf(title, someone)
				if !strings.HasPrefix(msgs[0].Text, want+"\n\n") {
					t.Fatalf("the title isn't %q: %q", want, msgs[0].Text)
				}
				if all := msgs[0].Subject + msgs[0].Text + msgs[0].HTML; strings.Contains(all, "Mallory") {
					t.Fatalf("the mail names who left: %s", all)
				}
			})
		}
	}
}

func TestAMailKindWithNoActorHasNoActorInItsTitle(t *testing.T) {
	w := newMailWorld(t)
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardDue: "instant"}})
	w.notice(notifications.KindCardDue, "Moved")
	w.svc.DrainEmailOnce(context.Background())
	msgs := w.box.messages()
	if len(msgs) != 1 || !strings.HasPrefix(msgs[0].Text, "A card of yours is due\n\n") || strings.Contains(msgs[0].Text, "Owner") {
		t.Fatalf("mails = %+v", msgs)
	}
}

func TestAnActorsNameIsOneShortLineInTheTitle(t *testing.T) {
	w := newMailWorld(t)
	long := strings.Repeat("Ab", 80)
	if _, err := w.db.Exec(`UPDATE users SET name = ? WHERE id = ?`, "Eve\r\nBcc: x@example.com \u202e\u2066  "+long, w.owner.id); err != nil {
		t.Fatal(err)
	}
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardComment: "instant"}})
	w.actedBy(notifications.KindCardComment, w.owner)
	w.svc.DrainEmailOnce(context.Background())
	msgs := w.box.messages()
	if len(msgs) != 1 {
		t.Fatalf("mails = %+v", msgs)
	}
	title, _, _ := strings.Cut(msgs[0].Text, "\n")
	if !strings.HasPrefix(title, "Eve Bcc: x@example.com ") || !strings.HasSuffix(title, "… commented on a card of yours") || strings.Contains(title, "\r") || strings.ContainsAny(title, "\u202e\u2066") {
		t.Fatalf("title = %q", title)
	}
	if utf8.RuneCountInString(title) > 60+utf8.RuneCountInString("… commented on a card of yours") {
		t.Fatalf("title is %d characters", utf8.RuneCountInString(title))
	}
	if strings.Contains(msgs[0].Subject, "Eve") {
		t.Fatalf("subject = %q", msgs[0].Subject)
	}
}
