package usageprices

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/currency"
)

//go:embed defaults.json
var bundledDefaults []byte

var defaultEngines = []string{"claude", "codex", "grok"}

type PriceSource string

const (
	SourceWorkspace PriceSource = "workspace"
	SourceDefault   PriceSource = "default"
)

type DefaultPrices struct {
	Currency string  `json:"currency"`
	Checked  string  `json:"checked"`
	Prices   []Price `json:"prices" apitypes:"nonnull"`
}

type defaultSet struct {
	public  DefaultPrices
	entries map[[2]string]micro
}

type defaultsFile struct {
	Currency string            `json:"currency"`
	Checked  string            `json:"checked"`
	Sources  map[string]string `json:"sources"`
	Prices   []Price           `json:"prices"`
}

var bundled = sync.OnceValues(func() (*defaultSet, error) { return parseDefaults(bundledDefaults) })

func parseDefaults(raw []byte) (*defaultSet, error) {
	var f defaultsFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("default prices: %w", err)
	}
	if !currency.Known(f.Currency) {
		return nil, errors.New("default prices: the currency isn't on the list")
	}
	checked, err := time.Parse(dayFormat, f.Checked)
	if err != nil || checked.Year() < 2000 {
		return nil, errors.New("default prices: checked is not a date")
	}
	entries, err := checkPrices(f.Prices)
	if err != nil {
		return nil, fmt.Errorf("default prices: %w", err)
	}
	set := &defaultSet{
		public:  DefaultPrices{Currency: f.Currency, Checked: f.Checked, Prices: slices.Clone(f.Prices)},
		entries: make(map[[2]string]micro, len(entries)),
	}
	for _, e := range entries {
		if !e.priced() {
			return nil, fmt.Errorf("default prices: %s %s has no price", e.engine, e.model)
		}
		if !slices.Contains(defaultEngines, e.engine) {
			return nil, fmt.Errorf("default prices: %q is not an engine with defaults", e.engine)
		}
		if !strings.HasPrefix(f.Sources[e.engine], "https://") {
			return nil, fmt.Errorf("default prices: %q has no source", e.engine)
		}
		set.entries[[2]string{e.engine, e.model}] = e.micro
	}
	return set, nil
}

func loadBundled() *defaultSet {
	set, err := bundled()
	if err != nil {
		slog.Error("usage prices: the bundled default prices are invalid and are not used", "err", err)
		return nil
	}
	return set
}

func (s *Service) WithDefaults(raw []byte) (*Service, error) {
	if raw == nil {
		s.defaults = nil
		return s, nil
	}
	set, err := parseDefaults(raw)
	if err != nil {
		return nil, err
	}
	s.defaults = set
	return s, nil
}

func (s *Service) defaultPrices() DefaultPrices {
	if s.defaults == nil {
		return DefaultPrices{Prices: []Price{}}
	}
	return s.defaults.public
}

func (d *defaultSet) appliesTo(workspaceCurrency string) map[[2]string]micro {
	if d == nil || (workspaceCurrency != "" && workspaceCurrency != d.public.Currency) {
		return nil
	}
	return d.entries
}
