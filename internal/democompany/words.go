package democompany

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

const isoDay = "2006-01-02"

var placeholder = regexp.MustCompile(`\{\{([a-z]+)(?::([^{}]*))?\}\}`)

var clock = regexp.MustCompile(`^([+-]?\d+) ([01]\d|2[0-3]):([0-5]\d)$`)

type words struct {
	today  time.Time
	people map[string]person
}

type person struct {
	id   int64
	name string
}

func (w words) workday(offset int) time.Time {
	day := w.today.AddDate(0, 0, offset)
	step := 1
	switch {
	case offset == 0:
		return day
	case offset < 0:
		step = -1
	}
	for day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		day = day.AddDate(0, 0, step)
	}
	return day
}

func (w words) expand(text string) (string, error) {
	var failed error
	out := placeholder.ReplaceAllStringFunc(text, func(match string) string {
		parts := placeholder.FindStringSubmatch(match)
		value, err := w.value(parts[1], parts[2])
		if err != nil && failed == nil {
			failed = fmt.Errorf("%s: %w", match, err)
		}
		return value
	})
	return out, failed
}

func (w words) value(kind, arg string) (string, error) {
	switch kind {
	case "date", "day":
		offset, err := strconv.Atoi(arg)
		if err != nil {
			return "", fmt.Errorf("needs a number of days")
		}
		if kind == "date" {
			return w.workday(offset).Format(isoDay), nil
		}
		return w.workday(offset).Format("Monday, January 2"), nil
	case "at":
		parts := clock.FindStringSubmatch(arg)
		if parts == nil {
			return "", fmt.Errorf("needs days and a time, like -2 09:30")
		}
		offset, err := strconv.Atoi(parts[1])
		if err != nil {
			return "", err
		}
		return w.workday(offset).Format(isoDay) + "T" + parts[2] + ":" + parts[3] + ":00Z", nil
	case "year":
		return w.today.Format("2006"), nil
	case "mention", "name":
		p, ok := w.people[arg]
		if !ok {
			return "", fmt.Errorf("names nobody in the company")
		}
		if kind == "name" {
			return p.name, nil
		}
		return fmt.Sprintf("@[%s](user:%d)", p.name, p.id), nil
	}
	return "", fmt.Errorf("is not a placeholder")
}

func (w words) expandAll(v any) (any, error) {
	switch v := v.(type) {
	case string:
		return w.expand(v)
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			value, err := w.expandAll(item)
			if err != nil {
				return nil, err
			}
			out[key] = value
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			value, err := w.expandAll(item)
			if err != nil {
				return nil, err
			}
			out[i] = value
		}
		return out, nil
	}
	return v, nil
}
