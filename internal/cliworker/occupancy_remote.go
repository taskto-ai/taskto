package cliworker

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

var ErrBadOccupancy = errors.New("the CLI worker's occupancy is not a set of counts")

type occupancyWire struct {
	Running       *json.RawMessage `json:"running"`
	Waiting       *json.RawMessage `json:"waiting"`
	MaxTurns      *json.RawMessage `json:"max_turns"`
	MaxPerUser    *json.RawMessage `json:"max_per_user"`
	BusiestPerson *json.RawMessage `json:"busiest_person"`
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
	var o Occupancy
	for _, f := range []struct {
		from *json.RawMessage
		to   *int
	}{{w.Running, &o.Running}, {w.Waiting, &o.Waiting}, {w.MaxTurns, &o.MaxTurns}, {w.MaxPerUser, &o.MaxPerUser}, {w.BusiestPerson, &o.BusiestPerson}} {
		v, err := wholeCount(f.from)
		if err != nil {
			return Occupancy{}, err
		}
		*f.to = v
	}
	return o, nil
}

func (c *Remote) Occupancy(ctx context.Context) (Occupancy, error) {
	ctx, cancel := context.WithTimeout(ctx, occupancyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin()+"/occupancy", nil)
	if err != nil {
		return Occupancy{}, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return Occupancy{}, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Occupancy{}, remoteFailure(res)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, occupancyMaxReply+1))
	if err != nil {
		return Occupancy{}, err
	}
	if len(body) > occupancyMaxReply {
		return Occupancy{}, ErrBadOccupancy
	}
	return parseOccupancy(body)
}
