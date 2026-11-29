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

	MaxWhoBytes    = 256
	MaxPresentList = 200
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
	list := h.presentList(ts)
	select {
	case s.ch <- Event{Seq: ts.seq, Type: TypePresence, Data: list}:
	default:
		s.present = false
		h.overflow(s, ts.seq)
		return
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

func (h *Hub) presentList(ts *topicState) json.RawMessage {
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
	users = users[:min(len(users), MaxPresentList)]
	var out bytes.Buffer
	out.WriteString(`{"members":[`)
	for i, u := range users {
		if i > 0 {
			out.WriteByte(',')
		}
		out.Write(seen[u].who)
	}
	out.WriteString(`]}`)
	return out.Bytes()
}

func (h *Hub) Present(topic Topic, user int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	ts := h.topics[topic]
	return ts != nil && h.isPresent(ts, user)
}
