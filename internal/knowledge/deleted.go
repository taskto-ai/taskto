package knowledge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"taskto.ai/taskto/internal/access"
)

type DeletedDocument struct {
	Path       string `json:"path"`
	Commit     string `json:"commit"`
	DeletedAt  string `json:"deleted_at"`
	Author     Person `json:"author"`
	Restorable bool   `json:"restorable"`
}

type DeletedDocumentList struct {
	Documents []DeletedDocument `json:"documents"`
	Next      string            `json:"next,omitempty"`
}

type deletedCursor struct {
	Space      int64  `json:"s"`
	Generation int64  `json:"g"`
	Head       string `json:"h"`
	Commit     string `json:"c"`
	Offset     int    `json:"o"`
}

func (s *Store) encodeDeletedCursor(c deletedCursor) string {
	b, _ := json.Marshal(c)
	mac := hmac.New(sha256.New, s.cursorKey[:])
	mac.Write(b)
	return base64.RawURLEncoding.EncodeToString(append(b, mac.Sum(nil)...))
}

func (s *Store) decodeDeletedCursor(v string, sp access.Space, head string) (deletedCursor, error) {
	var c deletedCursor
	b, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil || len(b) <= sha256.Size || len(b) > 1024 {
		return c, fmt.Errorf("%w: invalid cursor", ErrInvalid)
	}
	msg, sig := b[:len(b)-sha256.Size], b[len(b)-sha256.Size:]
	mac := hmac.New(sha256.New, s.cursorKey[:])
	mac.Write(msg)
	if !hmac.Equal(sig, mac.Sum(nil)) || json.Unmarshal(msg, &c) != nil || c.Space != sp.ID || c.Generation != sp.Generation || c.Head != head || !isHash(c.Commit) || c.Offset < 0 {
		return deletedCursor{}, fmt.Errorf("%w: invalid or expired cursor", ErrInvalid)
	}
	return c, nil
}

func (s *Store) DeletedDocuments(ctx context.Context, sp access.Space, cursor string, limit int) (DeletedDocumentList, error) {
	limit, err := pageLimit(limit, DefaultHistoryLimit, MaxHistoryLimit)
	if err != nil {
		return DeletedDocumentList{}, err
	}
	out := DeletedDocumentList{Documents: []DeletedDocument{}}
	err = s.read(ctx, sp, func(r *repo) error {
		r.hide(ctx)
		head, err := r.head()
		if err != nil {
			return err
		}
		if head == nil {
			if cursor != "" {
				return fmt.Errorf("%w: expired cursor", ErrInvalid)
			}
			return nil
		}
		c := head
		pos := deletedCursor{Space: sp.ID, Generation: sp.Generation, Head: head.Hash.String(), Commit: head.Hash.String()}
		if cursor != "" {
			pos, err = s.decodeDeletedCursor(cursor, sp, head.Hash.String())
			if err != nil {
				return err
			}
			c, err = object.GetCommit(r.st, plumbing.NewHash(pos.Commit))
			if err != nil {
				return err
			}
		}
		for scanned := 0; c != nil && scanned < 50; scanned++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			parent, err := r.parent(c)
			if err != nil {
				return err
			}
			if parent == nil {
				return nil
			}
			hidden, err := r.touchesHidden(parent, c)
			if err != nil {
				return err
			}
			if hidden {
				c, pos.Offset = parent, 0
				continue
			}
			var changes []Change
			if err := r.diff(ctx, parent.TreeHash, c.TreeHash, "", &changes); err != nil {
				return err
			}
			slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
			if pos.Offset > len(changes) {
				return fmt.Errorf("%w: invalid cursor", ErrInvalid)
			}
			for i := pos.Offset; i < len(changes); i++ {
				ch := changes[i]
				if ch.Version != "" || r.isHidden(ch.Path) {
					continue
				}
				old, err := r.entryAt(parent, ch.Path)
				if err != nil {
					return err
				}
				_, ptr, err := r.describe(ch.Path, old.Hash)
				if err != nil {
					return err
				}
				free, err := r.deletedPathFree(head, ch.Path)
				if err != nil {
					return err
				}
				entry := commitEntry(c)
				out.Documents = append(out.Documents, DeletedDocument{Path: ch.Path, Commit: parent.Hash.String(), DeletedAt: entry.Time, Author: entry.Author, Restorable: free && (ptr == nil || r.hasObject(ptr.oid))})
				if len(out.Documents) == limit {
					if i+1 < len(changes) {
						pos.Commit, pos.Offset = c.Hash.String(), i+1
					} else if parent != nil {
						pos.Commit, pos.Offset = parent.Hash.String(), 0
					} else {
						return nil
					}
					out.Next = s.encodeDeletedCursor(pos)
					return nil
				}
			}
			c, pos.Offset = parent, 0
		}
		if c != nil {
			pos.Commit = c.Hash.String()
			out.Next = s.encodeDeletedCursor(pos)
		}
		return nil
	})
	if errors.Is(err, errNoRepo) && cursor == "" {
		err = nil
	}
	return out, err
}

func (r *repo) deletedPathFree(head *object.Commit, name string) (bool, error) {
	tree, err := head.Tree()
	if err != nil {
		return false, err
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		e := findEntry(tree.Entries, part)
		if e == nil {
			key := newNameKey(part)
			for _, other := range tree.Entries {
				if key.same(other.Name) {
					return false, nil
				}
			}
			return true, nil
		}
		if i == len(parts)-1 || e.Mode != filemode.Dir {
			return false, nil
		}
		tree, err = object.GetTree(r.st, e.Hash)
		if err != nil {
			return false, err
		}
	}
	return false, nil
}
