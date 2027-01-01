package cliworker

import "strings"

type LimitTrail struct {
	reported bool
	worked   bool
	said     string
	tools    map[string]bool
}

func (l *LimitTrail) Follow(e Event, cli CLI, model string) {
	switch e.Type {
	case EventUsage:
		for _, limit := range e.Limits {
			if !limit.ReachedFor(cli, model) {
				continue
			}
			l.reported = true
			if limit.Status == "rejected" {
				l.worked, l.said = false, ""
			}
		}
	case EventText:
		if len(l.said) <= maxEventText {
			l.said += e.Text
		}
	case EventThinking:
		l.worked = true
	case EventTool:
		if e.Tool == nil || l.tools[e.Tool.ID] {
			return
		}
		if l.tools == nil {
			l.tools = map[string]bool{}
		}
		l.tools[e.Tool.ID] = true
		l.worked = true
	}
}

func (l *LimitTrail) Reported() bool { return l.reported }

func (l *LimitTrail) EndedBy(done Event, cli CLI, standing bool) bool {
	switch {
	case done.Type != EventDone || done.Status != StatusFailed || !l.reported && !standing:
		return false
	case cli == Antigravity:
		return done.Limited
	}
	return !l.wentOn(done.Text) || saysLimit(cli, done.Text)
}

func (l *LimitTrail) wentOn(end string) bool {
	said := strings.TrimSpace(l.said)
	rest, repeated := strings.CutPrefix(strings.TrimSpace(end), said)
	return l.worked || said != "" && (!repeated || rest != "" && rest[0] != '\n')
}
