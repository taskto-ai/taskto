package datasource

import (
	"context"
	"errors"
	"slices"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/quota"
)

type Kind string

const (
	StorageUsage  Kind = "storage_usage"
	Conversations Kind = "conversations"
	AIUsage       Kind = "ai_usage"
)

const ScopeViewer = "viewer"

var ErrUnavailable = errors.New("this data source isn't available")

type Spec struct {
	Scope       string
	SessionOnly bool
	Outputs     map[string]string
	Items       map[string][]string
}

func Specs() map[Kind]Spec {
	return map[Kind]Spec{StorageUsage: storageSpec, Conversations: conversationsSpec, AIUsage: aiUsageSpec, HostMetrics: hostSpec}
}

func Lookup(kind string) (Spec, bool) {
	spec, ok := Specs()[Kind(kind)]
	return spec, ok
}

func Kinds() []string {
	out := []string{}
	for kind := range Specs() {
		out = append(out, string(kind))
	}
	slices.Sort(out)
	return out
}

type Viewer struct {
	UserID      int64
	WorkspaceID int64
	Session     bool
}

type Reader interface {
	Read(ctx context.Context, v Viewer, kind Kind, outputs []string) (map[string]any, error)
}

type Sources struct {
	Storage       StorageFunc
	Conversations ConversationReader
	AIUsage       AIUsageFunc
	Now           func() time.Time
	Host          HostFunc
	Operator      OperatorFunc
}

type Services struct {
	Quota         *quota.Service
	Conversations *conversations.Service
	AIUsage       AIUsageFunc
}

func For(s Services) Sources {
	var out Sources
	if s.Quota != nil {
		out.Storage = s.Quota.Mine
	}
	if s.Conversations != nil {
		out.Conversations = s.Conversations
	}
	out.AIUsage = s.AIUsage
	return out
}

func (s Sources) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s Sources) Read(ctx context.Context, v Viewer, kind Kind, outputs []string) (map[string]any, error) {
	spec, ok := Specs()[kind]
	if !ok {
		return nil, ErrUnavailable
	}
	if spec.SessionOnly && !v.Session {
		return nil, ErrUnavailable
	}
	for _, name := range outputs {
		if _, known := spec.Outputs[name]; !known {
			return nil, ErrUnavailable
		}
	}
	var all map[string]any
	var err error
	switch kind {
	case StorageUsage:
		all, err = s.storage(ctx, v)
	case HostMetrics:
		all, err = s.host(ctx, v)
	case Conversations:
		all, err = s.conversations(ctx, v, outputs)
	case AIUsage:
		all, err = s.aiUsage(ctx, v)
	}
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(outputs))
	for _, name := range outputs {
		if value, present := all[name]; present {
			out[name] = value
		}
	}
	return out, nil
}
