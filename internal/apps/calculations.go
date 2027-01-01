package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/recordstore"
)

const (
	CalculateAdd      = "add"
	CalculateSubtract = "subtract"
	CalculateMultiply = "multiply"
)

var calculationOps = []string{CalculateAdd, CalculateSubtract, CalculateMultiply}

const (
	CalculationsCapability = "field.calculation"
	calculationsVersion    = 6
	minCalculationFields   = 2
	maxCalculationFields   = 8
	maxCalculationDecimals = 6
	recalculatedAction     = "app.recalculated"
)

type Calculation struct {
	Op       string   `json:"op"`
	Fields   []string `json:"fields" apitypes:"nonnull"`
	Decimals *int     `json:"decimals"`
}

func (c *Calculation) UnmarshalJSON(b []byte) error {
	type plain Calculation
	var p plain
	if err := strictObject(b, &p, "a calculation"); err != nil {
		return err
	}
	*c = Calculation(p)
	return nil
}

func (c *Calculation) renamed(names map[string]string) *Calculation {
	out := Calculation{Op: c.Op, Decimals: c.Decimals, Fields: make([]string, len(c.Fields))}
	for i, name := range c.Fields {
		out.Fields[i] = names[name]
	}
	return &out
}

func (f Field) calculated() bool { return f.Calculation != nil }

func (c Collection) calculates() bool { return slices.ContainsFunc(c.Fields, Field.calculated) }

func (c Collection) isCalculated(name string) bool {
	f, ok := c.field(name)
	return ok && f.calculated()
}

func (c Collection) checkCalculations() (bool, error) {
	earlier := map[string]Field{}
	uses := false
	for _, f := range c.Fields {
		if f.calculated() {
			uses = true
			if err := c.checkCalculation(f, earlier); err != nil {
				return true, invalidf("collection: field %q: %v", f.Name, err)
			}
		}
		earlier[f.Name] = f
	}
	return uses, nil
}

func (c Collection) checkCalculation(f Field, earlier map[string]Field) error {
	calc := f.Calculation
	switch {
	case f.Type != TypeNumber:
		return fmt.Errorf("only a number field has a calculation")
	case f.Required || f.RequiredWhen != nil:
		return fmt.Errorf("a calculated field is never required: make the fields it reads required")
	case f.Min != nil || f.Max != nil:
		return fmt.Errorf("a calculated field has no min and max: limit the fields it reads")
	case !slices.Contains(calculationOps, calc.Op):
		return fmt.Errorf("calculation: op is one of %s", strings.Join(calculationOps, ", "))
	case len(calc.Fields) < minCalculationFields || len(calc.Fields) > maxCalculationFields:
		return fmt.Errorf("calculation: fields names %d to %d number fields", minCalculationFields, maxCalculationFields)
	case calc.Decimals == nil || *calc.Decimals < 0 || *calc.Decimals > maxCalculationDecimals:
		return fmt.Errorf("calculation: decimals is required, 0 to %d", maxCalculationDecimals)
	}
	for _, name := range calc.Fields {
		read, ok := c.field(name)
		switch {
		case !ok || read.Type != TypeNumber:
			return fmt.Errorf("calculation: fields names %q, which is not a number field of the collection", name)
		case name == f.Name:
			return fmt.Errorf("calculation: a field can't read itself")
		case read.calculated() && !earlier[name].calculated():
			return fmt.Errorf("calculation: it reads the calculated field %q, which has to be declared before it", name)
		}
	}
	return nil
}

func exactly(v float64) *big.Rat {
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(v, 'g', -1, 64))
	if !ok {
		return new(big.Rat)
	}
	return r
}

func (c Collection) operand(name string, row map[string]any) (float64, bool) {
	f, declared := c.field(name)
	v, set := row[name]
	if !declared || !set {
		return 0, false
	}
	value, present, err := f.stored(v)
	n, isNumber := value.(float64)
	return n, err == nil && present && isNumber
}

func (c Collection) result(f Field, row map[string]any) (value float64, present bool, err error) {
	total := new(big.Rat)
	for i, name := range f.Calculation.Fields {
		n, ok := c.operand(name, row)
		if !ok {
			return 0, false, nil
		}
		switch part := exactly(n); {
		case i == 0:
			total.Set(part)
		case f.Calculation.Op == CalculateAdd:
			total.Add(total, part)
		case f.Calculation.Op == CalculateSubtract:
			total.Sub(total, part)
		default:
			total.Mul(total, part)
		}
	}
	decimals := *f.Calculation.Decimals
	text := total.FloatString(decimals)
	digits, _ := new(big.Int).SetString(strings.Replace(text, ".", "", 1), 10)
	if digits.CmpAbs(big.NewInt(maxSafe)) > 0 {
		limit, _ := new(big.Rat).SetFrac(big.NewInt(maxSafe), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)).Float64()
		if digits.Sign() < 0 {
			return 0, false, invalidAs(apierr.CodeAppFieldTooSmall, apierr.Params{"field": f.Name, "min": -limit}, "%s is at least %v", f.Name, -limit)
		}
		return 0, false, invalidAs(apierr.CodeAppFieldTooLarge, apierr.Params{"field": f.Name, "max": limit}, "%s is at most %v", f.Name, limit)
	}
	if digits.Sign() == 0 {
		return 0, true, nil
	}
	value, err = strconv.ParseFloat(text, 64)
	return value, err == nil, err
}

func (c Collection) settle(row map[string]any) (map[string]any, error) {
	if !c.calculates() {
		return row, nil
	}
	out := c.withoutCalculated(row)
	for _, f := range c.Fields {
		if !f.calculated() {
			continue
		}
		value, present, err := c.result(f, out)
		if err != nil {
			return nil, err
		}
		if present {
			out[f.Name] = value
		}
	}
	return out, nil
}

func (c Collection) withoutCalculated(row map[string]any) map[string]any {
	out := make(map[string]any, len(row))
	for name, v := range row {
		if !c.isCalculated(name) {
			out[name] = v
		}
	}
	return out
}

func (c Collection) recalculated(rows []Row) ([]Row, error) {
	if !c.calculates() {
		return rows, nil
	}
	out := make([]Row, len(rows))
	for i, r := range rows {
		data, err := c.settle(r.Data)
		if err != nil {
			return nil, err
		}
		out[i] = Row{ID: r.ID, Revision: r.Revision, Data: data}
	}
	return out, nil
}

func (c Collection) sameCalculation(other Collection, name string) bool {
	a, inA := c.field(name)
	b, inB := other.field(name)
	if inA != inB || a.Type != b.Type || !reflect.DeepEqual(a.Calculation, b.Calculation) {
		return false
	}
	if a.Calculation == nil {
		return true
	}
	return !slices.ContainsFunc(a.Calculation.Fields, func(read string) bool { return !c.sameCalculation(other, read) })
}

func (c Collection) recalculatesFor(live *Collection) bool {
	return live != nil && slices.ContainsFunc(c.Fields, func(f Field) bool { return f.calculated() && !c.sameCalculation(*live, f.Name) })
}

func (s *Service) recalculateRecords(ctx context.Context, tx *sql.Tx, a Actor, appID int64, before, after []Row) error {
	var updates []recordstore.AppUpdate
	for i, r := range after {
		if sameValue(before[i].Data, r.Data) {
			continue
		}
		raw, err := json.Marshal(r.Data)
		if err != nil {
			return err
		}
		updates = append(updates, recordstore.AppUpdate{ID: r.ID, Version: r.Revision + 1, Data: string(raw)})
	}
	if len(updates) == 0 {
		return nil
	}
	recs, err := s.records(ctx, tx, appID)
	if err != nil {
		return err
	}
	return recs.UpdateAll(ctx, updates, byPerson(now(), a, recalculatedAction))
}
