package toolapproval

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	Life                = 20 * time.Minute
	Keep                = time.Hour
	DenyHold            = 5 * time.Minute
	MaxPendingPerChat   = 8
	MaxPendingPerUser   = 32
	MaxRowsPerChat      = 128
	idPrefix            = "ta_"
	maxLifeMilliseconds = int64(Life / time.Millisecond)
	keepMilliseconds    = int64(Keep / time.Millisecond)

	denyHoldMilliseconds = int64(DenyHold / time.Millisecond)
)

type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func Hash(name string, args []byte) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%s|", len(name), name)
	_, _ = h.Write(args)
	return hex.EncodeToString(h.Sum(nil))
}

func Canonical(body []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

func CallHash(name string, args json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	canonical, err := Canonical(args)
	if err != nil {
		return "", err
	}
	return Hash(name, canonical), nil
}

func ArgumentObject(args json.RawMessage) (map[string]json.RawMessage, bool) {
	if len(bytes.TrimSpace(args)) == 0 {
		return map[string]json.RawMessage{}, true
	}
	d := json.NewDecoder(bytes.NewReader(args))
	var object map[string]json.RawMessage
	if d.Decode(&object) != nil || object == nil || foldedDuplicate(object) {
		return nil, false
	}
	for name, value := range object {
		if strings.EqualFold(name, "board") && foldedDuplicateIn(value) {
			return nil, false
		}
	}
	return object, true
}

func foldedDuplicateIn(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(raw, &object) == nil && foldedDuplicate(object)
}

func foldedDuplicate(object map[string]json.RawMessage) bool {
	names := make([]string, 0, len(object))
	for name := range object {
		if slices.ContainsFunc(names, func(other string) bool { return strings.EqualFold(name, other) }) {
			return true
		}
		names = append(names, name)
	}
	return false
}

var targetPaths = [][]string{{"board", "space_id"}, {"destination_space_id"}, {"space_id"}}

func Member(raw json.RawMessage, key string) (json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return nil, false
	}
	for name, value := range object {
		if strings.EqualFold(name, key) {
			return value, true
		}
	}
	return nil, false
}

func StringMember(args json.RawMessage, key string) string {
	raw, _ := Member(args, key)
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

func TargetSpaces(args json.RawMessage) []int64 {
	var ids []int64
	for _, path := range targetPaths {
		raw, ok := args, true
		for _, key := range path {
			if raw, ok = Member(raw, key); !ok {
				break
			}
		}
		var id int64
		if ok && json.Unmarshal(raw, &id) == nil && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func Targets(ctx context.Context, q Querier, args json.RawMessage) (string, error) {
	if _, shaped := ArgumentObject(args); !shaped {
		return "", ErrShape
	}
	var parts []string
	for _, path := range targetPaths {
		raw, ok := args, true
		for _, key := range path {
			if raw, ok = Member(raw, key); !ok {
				break
			}
		}
		if !ok {
			continue
		}
		var id int64
		if json.Unmarshal(raw, &id) != nil {
			parts = append(parts, strings.Join(path, ".")+"=?")
			continue
		}
		var generation int64
		err := q.QueryRowContext(ctx, `SELECT generation FROM spaces WHERE id = ?`, id).Scan(&generation)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		parts = append(parts, fmt.Sprintf("%s=%d:%d", strings.Join(path, "."), id, generation))
	}
	var space int64
	if raw, ok := Member(args, "space_id"); ok {
		_ = json.Unmarshal(raw, &space)
	}
	for _, key := range []string{"path", "from"} {
		name := StringMember(args, key)
		if name == "" {
			continue
		}
		var removed int64
		err := q.QueryRowContext(ctx, `SELECT COALESCE(max(r.id), 0) FROM document_removals r JOIN spaces s ON s.id = r.space_id AND s.generation = r.space_generation
			WHERE r.space_id = ? AND r.path = ?`, space, name).Scan(&removed)
		if err != nil {
			return "", err
		}
		if removed > 0 {
			parts = append(parts, fmt.Sprintf("%s.removed=%d", key, removed))
		}
	}
	return strings.Join(parts, ";"), nil
}

func ExactlyOne(res sql.Result, err, otherwise error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return otherwise
	}
	return nil
}
