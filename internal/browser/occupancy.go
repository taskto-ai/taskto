package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	occupancyTimeout  = time.Second
	occupancyMaxReply = 1 << 10
)

var ErrBadOccupancy = errors.New("the CLI worker's browser occupancy is not a pair of counts")

type Occupancy struct {
	Running int `json:"running"`
	Max     int `json:"max"`
}

type occupancyWire struct {
	Running *json.RawMessage `json:"running"`
	Max     *json.RawMessage `json:"max"`
}

func wholeCount(n *json.RawMessage) (int, error) {
	if n == nil {
		return 0, ErrBadOccupancy
	}
	raw := string(*n)
	if raw == "" || (len(raw) > 1 && raw[0] == '0') || strings.Trim(raw, "0123456789") != "" {
		return 0, ErrBadOccupancy
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return 0, ErrBadOccupancy
	}
	return int(v), nil
}

func parseOccupancy(body []byte) (Occupancy, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var w occupancyWire
	if err := dec.Decode(&w); err != nil {
		return Occupancy{}, errors.Join(ErrBadOccupancy, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Occupancy{}, ErrBadOccupancy
	}
	running, err := wholeCount(w.Running)
	if err != nil {
		return Occupancy{}, err
	}
	limit, err := wholeCount(w.Max)
	if err != nil {
		return Occupancy{}, err
	}
	return Occupancy{Running: running, Max: limit}, nil
}

func (c *Remote) Occupancy(ctx context.Context) (running, limit int, err error) {
	ctx, cancel := context.WithTimeout(ctx, occupancyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://cli-worker/browser/occupancy", nil)
	if err != nil {
		return 0, 0, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, 0, remoteError(res)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, occupancyMaxReply+1))
	if err != nil {
		return 0, 0, err
	}
	if len(body) > occupancyMaxReply {
		return 0, 0, ErrBadOccupancy
	}
	o, err := parseOccupancy(body)
	if err != nil {
		return 0, 0, err
	}
	return o.Running, o.Max, nil
}
