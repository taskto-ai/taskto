package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const occupancyTimeout = time.Second

var ErrBadOccupancy = errors.New("the CLI worker's occupancy is not a set of counts")

func (c *Remote) Occupancy(ctx context.Context) (Occupancy, error) {
	ctx, cancel := context.WithTimeout(ctx, occupancyTimeout)
	defer cancel()
	var raw json.RawMessage
	if err := c.do(ctx, cliowner.Account{}, http.MethodGet, "/occupancy", nil, &raw); err != nil {
		return Occupancy{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var o Occupancy
	if err := dec.Decode(&o); err != nil {
		return Occupancy{}, errors.Join(ErrBadOccupancy, err)
	}
	if o.Running < 0 || o.Waiting < 0 || o.MaxTurns < 0 || o.MaxPerUser < 0 || o.BusiestPerson < 0 {
		return Occupancy{}, ErrBadOccupancy
	}
	return o, nil
}
