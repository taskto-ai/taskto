package live

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
)

const (
	TypePresence = "presence"
	TypeJoin     = "join"
	TypeLeave    = "leave"

	MaxWhoBytes = 512

	partHead = `{"members":[`
	partMore = `],"last":false}`
	partLast = `],"last":true}`
)

func (h *Hub) announce(s *subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ts := h.topics[s.topic]
	if s.who == nil || s.detached || s.present || ts == nil {
		return
	}
	first := !h.isPresent(ts, s.user)
	s.present = true
	parts := h.presentParts(ts)
	if cap(s.ch)-len(s.ch) < len(parts) {
		s.present = false
		h.overflow(s, ts.seq)
		return
	}
	for _, part := range parts {
		s.ch <- Event{Seq: ts.seq, Type: TypePresence, Data: part}
	}
	if first {
		h.fanOut(ts, TypeJoin, s.who, s.user)
	}
}

func (h *Hub) leave(ts *topicState, s *subscriber) {
	if !s.present {
		return
	}
	s.present = false
	if len(ts.subs) == 0 || h.isPresent(ts, s.user) {
		return
	}
	h.fanOut(ts, TypeLeave, json.RawMessage(`{"user":`+strconv.FormatInt(s.user, 10)+`}`), 0)
}

func (h *Hub) isPresent(ts *topicState, user int64) bool {
	for s := range ts.subs {
		if s.present && s.user == user {
			return true
		}
	}
	return false
}

func (h *Hub) presentParts(ts *topicState) []json.RawMessage {
	seen := map[int64]*subscriber{}
	for s := range ts.subs {
		if s.present {
			seen[s.user] = s
		}
	}
	users := make([]int64, 0, len(seen))
	for u := range seen {
		users = append(users, u)
	}
	slices.Sort(users)
	var parts []json.RawMessage
	var out bytes.Buffer
	out.WriteString(partHead)
	count := 0
	for _, u := range users {
		who := seen[u].who
		if count > 0 && out.Len()+1+len(who)+len(partMore) > MaxEventBytes {
			out.WriteString(partMore)
			parts = append(parts, bytes.Clone(out.Bytes()))
			out.Reset()
			out.WriteString(partHead)
			count = 0
		}
		if count > 0 {
			out.WriteByte(',')
		}
		out.Write(who)
		count++
	}
	out.WriteString(partLast)
	return append(parts, bytes.Clone(out.Bytes()))
}

func (h *Hub) Present(topic Topic, user int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	ts := h.topics[topic]
	return ts != nil && h.isPresent(ts, user)
}

func (h *Hub) Watched(topic Topic) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	ts := h.topics[topic]
	return ts != nil && len(ts.subs) > 0
}
