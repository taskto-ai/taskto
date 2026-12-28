package speech

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	viewLang     = "taskto-view"
	maxViewBytes = 50_000
	maxViewDepth = 4
	maxTitle     = 120
	maxLabel     = 80
	maxUnit      = 16
	maxCell      = 300
	maxPoints    = 120
	maxSeries    = 6
	maxItems     = 8
	maxViewCols  = 12
	maxRows      = 200
	maxDecimals  = 10
	smallest     = 1e-6
	largest      = 1e15
)

var (
	controlRe = regexp.MustCompile(`[\p{Cc}\x{061c}\x{200e}\x{200f}\x{2028}-\x{202e}\x{2066}-\x{2069}]`)
	showsRe   = regexp.MustCompile(`[^\p{Z}\p{Cc}\p{Cf}]`)
	weekRe    = regexp.MustCompile(`^(\d{4})-W(\d{2})$`)

	errView = errors.New("not a view")
)

var viewOmitted = map[string]map[string]string{
	"en": {"chart": "chart omitted: ", "table": "table omitted: "},
	"pt": {"chart": "gráfico omitido: ", "table": "tabela omitida: "},
}

var monthsInPortuguese = [...]string{
	"janeiro", "fevereiro", "março", "abril", "maio", "junho",
	"julho", "agosto", "setembro", "outubro", "novembro", "dezembro",
}

var weekWord = map[string]string{"en": "Week", "pt": "Semana"}

func readViewNumber(written json.Number) (float64, error) {
	n, err := written.Float64()
	mantissa, _, _ := strings.Cut(strings.ToLower(written.String()), "e")
	if err == nil && n == 0 && strings.ContainsAny(mantissa, "123456789") {
		return 0, errView
	}
	return n, err
}

func readViewValue(d *json.Decoder, depth int) (any, error) {
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	if written, ok := token.(json.Number); ok {
		return readViewNumber(written)
	}
	open, nested := token.(json.Delim)
	if !nested {
		return token, nil
	}
	if depth == maxViewDepth {
		return nil, errView
	}
	list, fields := []any{}, map[string]any{}
	for d.More() {
		key := ""
		if open == '{' {
			read, err := d.Token()
			if err != nil {
				return nil, err
			}
			key, _ = read.(string)
			if _, twice := fields[key]; twice {
				return nil, errView
			}
		}
		value, err := readViewValue(d, depth+1)
		if err != nil {
			return nil, err
		}
		if open == '{' {
			fields[key] = value
		} else {
			list = append(list, value)
		}
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	if open == '{' {
		return fields, nil
	}
	return list, nil
}

func viewFields(value any, needed, optional string) map[string]any {
	fields, _ := value.(map[string]any)
	want := strings.Fields(needed)
	for _, key := range want {
		if _, ok := fields[key]; !ok {
			return nil
		}
	}
	want = append(want, strings.Fields(optional)...)
	for key := range fields {
		if !slices.Contains(want, key) {
			return nil
		}
	}
	return fields
}

func viewList(value any, most int, each func(any) bool) bool {
	list, _ := value.([]any)
	if len(list) == 0 || len(list) > most {
		return false
	}
	for _, item := range list {
		if !each(item) {
			return false
		}
	}
	return true
}

func isText(value any, most int) bool {
	s, ok := value.(string)
	return ok && !controlRe.MatchString(s) && utf8.RuneCountInString(s) <= most
}

func isWords(value any, most int) bool {
	s, _ := value.(string)
	return isText(value, most) && showsRe.MatchString(s)
}

func isLabel(value any) bool { return isWords(value, maxLabel) }

func isNumber(value any) bool {
	n, ok := value.(float64)
	size := math.Abs(n)
	return ok && (size == 0 || size >= smallest && size <= largest)
}

func isUnit(fields map[string]any) bool {
	unit, written := fields["unit"]
	return !written || isText(unit, maxUnit)
}

func isChart(value any) bool {
	chart := viewFields(value, "type title variant x series", "unit stacked")
	variant, _ := chart["variant"].(string)
	stacked, written := chart["stacked"]
	_, isBool := stacked.(bool)
	if chart == nil || variant != "line" && variant != "bar" && variant != "area" || written && !isBool ||
		!isUnit(chart) || !viewList(chart["x"], maxPoints, isLabel) {
		return false
	}
	x, _ := chart["x"].([]any)
	draws := false
	return viewList(chart["series"], maxSeries, func(item any) bool {
		line := viewFields(item, "name values", "")
		values, _ := line["values"].([]any)
		return line != nil && isLabel(line["name"]) && len(values) == len(x) &&
			viewList(line["values"], maxPoints, func(value any) bool {
				draws = draws || value != nil
				return value == nil || isNumber(value)
			})
	}) && draws
}

func isStats(value any) bool {
	stats := viewFields(value, "type title items", "")
	return stats != nil && viewList(stats["items"], maxItems, func(item any) bool {
		stat := viewFields(item, "label value", "unit")
		return stat != nil && isLabel(stat["label"]) && (isLabel(stat["value"]) || isNumber(stat["value"])) && isUnit(stat)
	})
}

func isTable(value any) bool {
	table := viewFields(value, "type title columns rows", "")
	if table == nil || !viewList(table["columns"], maxViewCols, isLabel) {
		return false
	}
	columns, _ := table["columns"].([]any)
	return viewList(table["rows"], maxRows, func(row any) bool {
		cells, _ := row.([]any)
		return len(cells) == len(columns) && viewList(row, maxViewCols, func(cell any) bool {
			return cell == nil || isNumber(cell) || isText(cell, maxCell)
		})
	})
}

func readView(source string) map[string]any {
	if len(source) > maxViewBytes || !json.Valid([]byte(source)) {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(source))
	decoder.UseNumber()
	value, err := readViewValue(decoder, 0)
	if err != nil {
		return nil
	}
	view, _ := value.(map[string]any)
	if !isWords(view["title"], maxTitle) {
		return nil
	}
	kind, _ := view["type"].(string)
	if kind == "chart" && isChart(view) || kind == "stats" && isStats(view) || kind == "table" && isTable(view) {
		return view
	}
	return nil
}

func sayView(source, language string) string {
	view := readView(source)
	if view == nil {
		return ""
	}
	kind, _ := view["type"].(string)
	title, _ := view["title"].(string)
	if kind != "stats" {
		return viewOmitted[language][kind] + title
	}
	items, _ := view["items"].([]any)
	said := make([]string, len(items))
	for i, item := range items {
		stat, _ := item.(map[string]any)
		label, _ := stat["label"].(string)
		unit, _ := stat["unit"].(string)
		said[i] = strings.TrimSpace(label + " " + sayValue(stat["value"], language) + " " + unit)
	}
	return title + ": " + strings.Join(said, "; ")
}

func sayValue(value any, language string) string {
	if n, ok := value.(float64); ok {
		return sayNumber(n, language)
	}
	written, _ := value.(string)
	return sayDate(written, language)
}

func sayNumber(n float64, language string) string {
	exact, ok := new(big.Rat).SetString(strconv.FormatFloat(n, 'f', -1, 64))
	if !ok {
		return ""
	}
	written := strings.TrimRight(strings.TrimRight(exact.FloatString(maxDecimals), "0"), ".")
	if language == "pt" {
		return strings.ReplaceAll(written, ".", ",")
	}
	return written
}

func sayDate(written, language string) string {
	if day, err := time.Parse(time.DateOnly, written); err == nil {
		if language == "pt" {
			return fmt.Sprintf("%d de %s de %s", day.Day(), monthsInPortuguese[day.Month()-1], written[:4])
		}
		return fmt.Sprintf("%s %d, %s", day.Month(), day.Day(), written[:4])
	}
	if month, err := time.Parse("2006-01", written); err == nil {
		if language == "pt" {
			return monthsInPortuguese[month.Month()-1] + " de " + written[:4]
		}
		return month.Month().String() + " " + written[:4]
	}
	if week := weekRe.FindStringSubmatch(written); week != nil {
		if n, _ := strconv.Atoi(week[2]); n >= 1 && n <= 53 {
			return fmt.Sprintf("%s %d, %s", weekWord[language], n, week[1])
		}
	}
	return written
}
