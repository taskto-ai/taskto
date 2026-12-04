package cliworker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	DefaultTurnTimeout = 30 * time.Minute
	MaxTurnTTL         = 2 * time.Hour

	NodeMaxHealthReply = 4 << 10
	NodeMaxStartBody   = 3 << 19
	NodeMaxSmallReply  = 64 << 10
	NodeMaxSmallBody   = 16 << 10
	NodeMaxEventsReply = 1 << 20
	NodeMaxErrorReply  = 64 << 10
	NodePageEvents     = 256
	NodeMaxListed      = 64
	NodeCallTimeout    = 30 * time.Second
	NodePollTimeout    = 35 * time.Second

	maxVersionText = 64
	maxToolsToken  = 1024
)

var (
	ErrBadReply        = errors.New("the computer sent a reply the server does not accept")
	ErrReplyTooLarge   = fmt.Errorf("%w: too large", ErrBadReply)
	ErrRequestTooLarge = errors.New("the request is too large to send")
	ErrRedirect        = fmt.Errorf("%w: it redirected", ErrBadReply)
	ErrNotNodeStart    = errors.New("a paired computer starts a turn only through StartNodeTurn")
)

type NodeCLI struct {
	Found   bool   `json:"found"`
	Version string `json:"version,omitempty"`
}

type NodeHealth struct {
	Version         string          `json:"version"`
	Protocol        int             `json:"protocol"`
	OS              string          `json:"os"`
	Arch            string          `json:"arch"`
	Boot            string          `json:"boot"`
	CLIs            map[CLI]NodeCLI `json:"clis"`
	AllowUnprompted bool            `json:"allow_unprompted"`
}

func (h NodeHealth) Check() error {
	switch {
	case h.Version == "" || len(h.Version) > maxVersionText || len(h.OS) > maxVersionText || len(h.Arch) > maxVersionText:
		return errors.New("invalid version, os or arch")
	case h.Protocol <= 0:
		return errors.New("invalid protocol")
	case !turnIDPattern.MatchString(h.Boot):
		return errors.New("invalid boot id")
	case len(h.CLIs) > len(CLIs):
		return errors.New("too many CLIs")
	}
	for cli, info := range h.CLIs {
		if !cli.Valid() || len(info.Version) > maxVersionText {
			return errors.New("invalid CLI entry")
		}
	}
	return nil
}

type NodeTurnSpec struct {
	ID              string      `json:"id"`
	User            int64       `json:"user"`
	Identity        string      `json:"identity"`
	CLI             CLI         `json:"cli"`
	Slot            Slot        `json:"slot,omitempty"`
	Model           string      `json:"model,omitempty"`
	Conversation    int64       `json:"conversation"`
	Session         string      `json:"session,omitempty"`
	FallbackSession string      `json:"fallback_session,omitempty"`
	Resume          bool        `json:"resume,omitempty"`
	Prompt          string      `json:"prompt"`
	FreshPrompt     string      `json:"fresh_prompt,omitempty"`
	Permissions     Permissions `json:"permissions,omitempty"`
	ToolsToken      string      `json:"tools_token,omitempty"`
	TTLMillis       int64       `json:"ttl_ms"`
}

func (s NodeTurnSpec) TurnSpec() TurnSpec {
	return TurnSpec{
		ID: s.ID, User: s.User, Identity: s.Identity, CLI: s.CLI, Slot: s.Slot, Model: s.Model,
		Conversation: s.Conversation, Session: s.Session, Resume: s.Resume, Prompt: s.Prompt,
		FreshPrompt: s.FreshPrompt, Permissions: s.Permissions,
	}
}

func (s NodeTurnSpec) Check() error {
	switch {
	case !s.CLI.Valid():
		return errors.New("this CLI does not run on a paired computer")
	case s.TTLMillis <= 0 || s.TTLMillis > int64(MaxTurnTTL/time.Millisecond):
		return errors.New("invalid time to live")
	case s.CLI == Codex && s.FallbackSession != "":
		return errors.New("codex has no fallback session")
	case s.CLI != Codex && s.FallbackSession != "" && (!sessionPattern.MatchString(s.FallbackSession) || s.FallbackSession == s.Session):
		return errors.New("invalid fallback session ID")
	case s.ToolsToken != "" && (len(s.ToolsToken) > maxToolsToken || !proxyTokenPattern.MatchString(s.ToolsToken)):
		return errors.New("invalid tools token")
	}
	return s.TurnSpec().check()
}

type NodeStartReply struct {
	Attached *bool `json:"attached"`
}

type NodeTurnSummary struct {
	ID   string `json:"id"`
	Over bool   `json:"over"`
}

type NodeTurnList struct {
	Turns []NodeTurnSummary `json:"turns"`
}

type NodeTurnInfo struct {
	ID           string `json:"id"`
	User         int64  `json:"user"`
	Conversation int64  `json:"conversation"`
	CLI          CLI    `json:"cli"`
	Over         bool   `json:"over"`
}

type NodeEventsPage struct {
	Events []Event `json:"events"`
	Done   bool    `json:"done"`
}

type NodeStopReply struct {
	Over *bool `json:"over"`
}

type NodeToolsToken struct {
	Token string `json:"token"`
	Seq   int64  `json:"seq"`
}

func (t NodeToolsToken) Check() error {
	if t.Seq <= 0 || len(t.Token) > maxToolsToken || !proxyTokenPattern.MatchString(t.Token) {
		return errors.New("invalid tools token")
	}
	return nil
}

type NodePermissionList struct {
	Requests []PermissionRequest `json:"requests"`
}

func DecodeStrict(r io.Reader, limit int64, v any) error {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return ErrReplyTooLarge
	}
	return decodeStrictBytes(data, v)
}

func decodeStrictBytes(data []byte, v any) error {
	if err := checkKeys(data, reflect.TypeOf(v)); err != nil {
		return fmt.Errorf("%w: %w", ErrBadReply, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: it does not match the contract", ErrBadReply)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: data after the value", ErrBadReply)
	}
	return nil
}

var (
	errNotJSON   = errors.New("it is not valid JSON")
	errTooDeep   = errors.New("it is nested too deeply")
	errDuplicate = errors.New("a field is named twice")
	errNotNamed  = errors.New("a field the contract does not name")
)

var unmarshalerType = reflect.TypeFor[json.Unmarshaler]()

func checkKeys(data []byte, t reflect.Type) error {
	return walkKeys(json.NewDecoder(bytes.NewReader(data)), t, 0)
}

func indirect(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

type fieldCandidate struct {
	typ    reflect.Type
	depth  int
	tagged bool
}

func exactFields(t reflect.Type, into map[string]reflect.Type) {
	candidates := map[string][]fieldCandidate{}
	visited := map[reflect.Type]bool{}
	level, counts := []reflect.Type{t}, map[reflect.Type]int{t: 1}
	for depth := 0; len(level) > 0; depth++ {
		var next []reflect.Type
		nextCounts := map[reflect.Type]int{}
		for _, typ := range level {
			if visited[typ] {
				continue
			}
			visited[typ] = true
			for i := range typ.NumField() {
				f := typ.Field(i)
				tag := f.Tag.Get("json")
				name, _, _ := strings.Cut(tag, ",")
				switch {
				case tag == "-":
				case f.Anonymous && name == "" && indirect(f.Type).Kind() == reflect.Struct:
					inner := indirect(f.Type)
					if nextCounts[inner]++; nextCounts[inner] == 1 {
						next = append(next, inner)
					}
				case !f.IsExported():
				default:
					c := fieldCandidate{f.Type, depth, name != ""}
					if name == "" {
						name = f.Name
					}
					for range counts[typ] {
						candidates[name] = append(candidates[name], c)
					}
				}
			}
		}
		level, counts = next, nextCounts
	}
	for name, cs := range candidates {
		var best []fieldCandidate
		for _, c := range cs {
			switch {
			case len(best) == 0 || c.depth < best[0].depth:
				best = []fieldCandidate{c}
			case c.depth == best[0].depth:
				best = append(best, c)
			}
		}
		if len(best) > 1 {
			best = slices.DeleteFunc(best, func(c fieldCandidate) bool { return !c.tagged })
		}
		if len(best) == 1 {
			into[name] = best[0].typ
		}
	}
}

func walkKeys(dec *json.Decoder, t reflect.Type, depth int) error {
	tok, err := dec.Token()
	if err != nil {
		return errNotJSON
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	if depth > 32 {
		return errTooDeep
	}
	t = indirect(t)
	if delim == '[' {
		var elem reflect.Type
		if t != nil && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) {
			elem = t.Elem()
		}
		for dec.More() {
			if err := walkKeys(dec, elem, depth+1); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return errNotJSON
		}
		return nil
	}
	var fields map[string]reflect.Type
	var elem reflect.Type
	if t != nil {
		switch {
		case t.Kind() == reflect.Struct && !reflect.PointerTo(t).Implements(unmarshalerType):
			fields = map[string]reflect.Type{}
			exactFields(t, fields)
		case t.Kind() == reflect.Map:
			elem = t.Elem()
		}
	}
	seen := map[string]bool{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return errNotJSON
		}
		name := foldKey(key.(string))
		if seen[name] {
			return errDuplicate
		}
		seen[name] = true
		next := elem
		if fields != nil {
			ft, ok := fields[key.(string)]
			if !ok {
				return errNotNamed
			}
			next = ft
		}
		if err := walkKeys(dec, next, depth+1); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return errNotJSON
	}
	return nil
}

func foldKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		b.WriteRune(least)
	}
	return b.String()
}
