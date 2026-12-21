package adoption

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/audit"
)

type Format string

const (
	FormatJSON Format = "json"
	FormatCSV  Format = "csv"
)

var ErrFormat = errors.New("the export format is json or csv")

var csvHeader = []string{"from", "to", "scope", "position", "group", "metric", "status", "value", "basis", "at_least"}

type ExportInput struct {
	RangeInput
	Format *string `json:"format"`
}

type ExportFile struct {
	Name        string
	ContentType string
	Body        []byte
}

func formatOf(in ExportInput) (Format, error) {
	if in.Format == nil {
		return "", ErrFormat
	}
	switch f := Format(*in.Format); f {
	case FormatJSON, FormatCSV:
		return f, nil
	}
	return "", ErrFormat
}

func rangeDays(from, to string) (int64, error) {
	start, err := time.Parse(dayFormat, from)
	if err != nil {
		return 0, ErrRange
	}
	end, err := time.Parse(dayFormat, to)
	if err != nil {
		return 0, ErrRange
	}
	return int64(end.Sub(start)/(24*time.Hour)) + 1, nil
}

func (s *Service) Export(ctx context.Context, workspace, actor int64, in ExportInput) (ExportFile, error) {
	format, err := formatOf(in)
	if err != nil {
		return ExportFile{}, err
	}
	from, to := s.rangeOf(in.RangeInput)
	if err := s.checkRange(from, to); err != nil {
		return ExportFile{}, err
	}
	days, err := rangeDays(from, to)
	if err != nil {
		return ExportFile{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ExportFile{}, err
	}
	defer func() { _ = tx.Rollback() }()
	overview, err := overviewIn(ctx, tx, workspace, actor, from, to)
	if err != nil {
		return ExportFile{}, err
	}
	file, err := render(overview, format)
	if err != nil {
		return ExportFile{}, err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.AdoptionReportExported, TargetType: audit.TargetWorkspace, Target: workspace,
		Details: audit.Details{"format": string(format), "days": days},
	}); err != nil {
		return ExportFile{}, err
	}
	if err := tx.Commit(); err != nil {
		return ExportFile{}, err
	}
	return file, nil
}

func render(o Overview, format Format) (ExportFile, error) {
	name := fmt.Sprintf("adoption-report-%s_%s.%s", o.From, o.To, format)
	if format == FormatJSON {
		body, err := json.MarshalIndent(o, "", "  ")
		if err != nil {
			return ExportFile{}, err
		}
		return ExportFile{Name: name, ContentType: "application/json", Body: append(body, '\n')}, nil
	}
	body, err := csvOf(o)
	if err != nil {
		return ExportFile{}, err
	}
	return ExportFile{Name: name, ContentType: "text/csv; charset=utf-8", Body: body}, nil
}

type csvRows struct {
	from, to string
	rows     [][]string
}

func (c *csvRows) add(scope string, position int, group, metric string, status Status, value, basis, atLeast string) {
	pos := ""
	if position > 0 {
		pos = strconv.Itoa(position)
	}
	c.rows = append(c.rows, []string{c.from, c.to, scope, pos, guardCell(group), metric, string(status), value, basis, atLeast})
}

func (c *csvRows) figure(scope string, position int, group, metric string, f Figure) {
	value := string(f.Status)
	if f.Status == StatusShown && f.Value != nil {
		value = strconv.FormatInt(*f.Value, 10)
	}
	c.add(scope, position, group, metric, f.Status, value, "", "")
}

func (c *csvRows) usage(scope string, position int, group string, u Figures) {
	c.figure(scope, position, group, "members", u.Members)
	c.figure(scope, position, group, "agent_users", u.AgentUsers)
	c.figure(scope, position, group, "turns", u.Turns)
	c.figure(scope, position, group, "input_tokens", u.InputTokens)
	c.figure(scope, position, group, "output_tokens", u.OutputTokens)
	if e := u.Estimate; e != nil {
		c.add(scope, position, group, "estimate_minutes", StatusShown, strconv.FormatInt(e.Minutes, 10), string(e.Basis), strconv.FormatBool(e.AtLeast))
		c.add(scope, position, group, "estimate_minutes_per_turn", StatusShown, strconv.FormatInt(e.MinutesPerTurn, 10), string(e.Basis), "")
	}
}

func (c *csvRows) created(scope string, position int, group string, m MadeFigures) {
	c.figure(scope, position, group, "apps_total", m.Apps.Total)
	c.figure(scope, position, group, "apps_by_agent", m.Apps.ByAgent)
	c.figure(scope, position, group, "apps_by_person", m.Apps.ByPerson)
	c.figure(scope, position, group, "cards_total", m.Cards.Total)
	c.figure(scope, position, group, "cards_by_agent", m.Cards.ByAgent)
	c.figure(scope, position, group, "cards_by_person", m.Cards.ByPerson)
}

func csvOf(o Overview) ([]byte, error) {
	c := &csvRows{from: o.From, to: o.To}
	c.add("report", 0, "", "min_group", StatusShown, strconv.FormatInt(o.MinGroup, 10), "", "")
	if w := o.Workspace; w == nil {
		c.add("workspace", 0, "", "workspace", StatusSuppressed, string(StatusSuppressed), "", "")
	} else {
		c.usage("workspace", 0, "", w.Usage)
		c.created("workspace", 0, "", w.Created)
		c.figure("workspace", 0, "", "conversations_total", w.Conversations.Total)
		c.figure("workspace", 0, "", "conversations_manual", w.Conversations.Manual)
		c.figure("workspace", 0, "", "conversations_app", w.Conversations.App)
		c.figure("workspace", 0, "", "conversations_routine", w.Conversations.Routine)
	}
	for _, g := range o.Groups {
		if g.Status != StatusShown || g.Usage == nil || g.Created == nil {
			c.add("group", g.Position, "", "group", StatusSuppressed, string(StatusSuppressed), "", "")
			continue
		}
		name := ""
		if g.Name != nil {
			name = *g.Name
		}
		c.usage("group", g.Position, name, *g.Usage)
		c.created("group", g.Position, name, *g.Created)
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(csvHeader); err != nil {
		return nil, err
	}
	if err := w.WriteAll(c.rows); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func guardCell(s string) string {
	t := strings.TrimLeft(s, " ")
	if t != "" && strings.ContainsRune("=+-@\t\r\n", rune(t[0])) {
		return "'" + s
	}
	return s
}
