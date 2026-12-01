package boards

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/mention"
	"taskto.ai/taskto/internal/notifications"
)

var anonymizedMentionPattern = regexp.MustCompile(`@\[(?:[^\]\[\\\n]|\\\|){1,200}\]\(user:([0-9]{1,18})\)`)

const maxMentions = 20

func Mentions(body string) []int64 { return mention.Parse(body) }

type recipient struct {
	user int64
	kind string
}

func commentRecipients(ctx context.Context, tx *sql.Tx, sp access.Space, a Actor, boardID, cardID int64, body string) ([]recipient, error) {
	var out []recipient
	told := map[int64]bool{a.UserID: true}
	add := func(id int64, kind string) error {
		if told[id] {
			return nil
		}
		told[id] = true
		ok, err := access.CanReadIn(ctx, tx, id, sp.ID)
		if err != nil || !ok {
			return err
		}
		out = append(out, recipient{id, kind})
		return nil
	}
	for _, id := range Mentions(body) {
		if err := add(id, notifications.KindCardMention); err != nil {
			return nil, err
		}
	}
	var assignee sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT c.assignee_id FROM cards c JOIN boards b ON b.id = c.board_id
		WHERE c.id = ? AND b.id = ? AND b.space_id = ?`, cardID, boardID, sp.ID).Scan(&assignee)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if assignee.Valid {
		if err := add(assignee.Int64, notifications.KindCardComment); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) mentionedPeople(ctx context.Context, sp access.Space, viewer int64, comments []Comment) error {
	var named map[int64]string
	for i := range comments {
		cm := &comments[i]
		cm.Mentions = []MentionedPerson{}
		ids := Mentions(cm.Body)
		if len(ids) == 0 {
			continue
		}
		if named == nil {
			_, members, err := s.access.ReadableSpaceMembers(ctx, viewer, sp.WorkspaceID, sp.ID, auth.RosterPage{})
			if err != nil {
				return err
			}
			named = make(map[int64]string, len(members))
			for _, m := range members {
				named[m.ID] = m.Name
			}
		}
		for _, id := range ids {
			if name, ok := named[id]; ok {
				cm.Mentions = append(cm.Mentions, MentionedPerson{ID: id, Name: name})
			}
		}
	}
	return nil
}

const DeletedMention = 0

func AnonymizeMentions(ctx context.Context, tx *sql.Tx, userID int64, label string) (int64, error) {
	type row struct {
		id   int64
		body string
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, body FROM card_comments WHERE instr(body, '(user:') > 0`)
	if err != nil {
		return 0, err
	}
	var todo []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.body); err != nil {
			_ = rows.Close()
			return 0, err
		}
		todo = append(todo, r)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	var n int64
	for _, r := range todo {
		body := anonymizedMentionPattern.ReplaceAllStringFunc(r.body, func(m string) string {
			sub := anonymizedMentionPattern.FindStringSubmatch(m)
			if len(sub) != 2 {
				return m
			}
			if id, err := strconv.ParseInt(sub[1], 10, 64); err != nil || id != userID {
				return m
			}
			return "@[" + label + "](user:" + strconv.Itoa(DeletedMention) + ")"
		})
		if body == r.body {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE card_comments SET body = ? WHERE id = ?`, body, r.id); err != nil {
			return 0, err
		}
		n++
	}
	return n, nil
}
