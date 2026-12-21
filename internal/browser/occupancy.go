package browser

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

var ErrBadOccupancy = errors.New("the CLI worker's browser occupancy is not a pair of counts")

type Occupancy struct {
	Running int `json:"running"`
	Max     int `json:"max"`
}

func (c *Remote) Occupancy(ctx context.Context) (running, limit int, err error) {
	ctx, cancel := context.WithTimeout(ctx, occupancyTimeout)
	defer cancel()
	var raw json.RawMessage
	if err := c.do(ctx, cliowner.Account{}, http.MethodGet, "/browser/occupancy", nil, &raw); err != nil {
		return 0, 0, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var o Occupancy
	if err := dec.Decode(&o); err != nil {
		return 0, 0, errors.Join(ErrBadOccupancy, err)
	}
	if o.Running < 0 || o.Max < 0 {
		return 0, 0, ErrBadOccupancy
	}
	return o.Running, o.Max, nil
}
