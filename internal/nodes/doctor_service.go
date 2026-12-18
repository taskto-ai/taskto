package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

type NodeDoctor struct {
	ReadAt string       `json:"read_at"`
	Stale  bool         `json:"stale"`
	Checks []DoctorLine `json:"checks" apitypes:"nonnull"`
}

func (s *Service) storeDoctor(ctx context.Context, node, user int64, epochs lossEpochs, lines []DoctorLine) error {
	data, err := json.Marshal(lines)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO node_doctor(node_id,checks,read_at) SELECT id,?,? FROM nodes WHERE id=? AND user_id=? AND `+nodeLive+sameEpochs+` ON CONFLICT(node_id) DO UPDATE SET checks=excluded.checks,read_at=excluded.read_at`, string(data), s.now().UnixMilli(), node, user, epochs.node, epochs.user)
	if err != nil {
		return err
	}
	return exactlyOne(res, nil)
}

func (s *Service) readDoctor(ctx context.Context, e *Reservation) error {
	cc := e.Client()
	if cc == nil {
		return errDoctorOffline
	}
	lines, err := fetchDoctor(ctx, cc, doctorWait)
	if err != nil {
		return err
	}
	return s.storeDoctor(ctx, e.node, e.user, e.epochs, lines)
}

func (s *Service) RefreshDoctor(ctx context.Context, user, node int64) error {
	e := s.reg.Current(node)
	if e == nil || e.user != user || e.Client() == nil {
		return errDoctorOffline
	}
	if err := s.readDoctor(ctx, e); err != nil {
		if errors.Is(err, ErrRefused) {
			return errDoctorOffline
		}
		return errDoctorUnavailable
	}
	return nil
}

var (
	errDoctorOffline     = apierr.New(http.StatusConflict, apierr.CodeNodeOffline, "this computer isn't connected")
	errDoctorUnavailable = apierr.New(http.StatusBadGateway, apierr.CodeNodeDoctorUnavailable, "this computer gave no check results")
)

func (s *Service) queueDoctor(e *Reservation) {
	if !s.admit() {
		return
	}
	go func() {
		defer s.work.Done()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-e.done:
				cancel()
			case <-ctx.Done():
			}
		}()
		_ = s.readDoctor(ctx, e)
	}()
}

func (s *Service) doctorsOf(ctx context.Context, q querier, user int64) (map[int64]NodeDoctor, error) {
	rows, err := q.QueryContext(ctx, `SELECT d.node_id,d.checks,d.read_at FROM node_doctor d JOIN nodes n ON n.id=d.node_id WHERE n.user_id=? AND n.removed_at IS NULL`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]NodeDoctor{}
	now := s.now()
	for rows.Next() {
		var id, readAt int64
		var raw string
		if err := rows.Scan(&id, &raw, &readAt); err != nil {
			return nil, err
		}
		var lines []DoctorLine
		if json.Unmarshal([]byte(raw), &lines) != nil || !validDoctor(lines) {
			continue
		}
		at := time.UnixMilli(readAt)
		out[id] = NodeDoctor{ReadAt: at.UTC().Format(time.RFC3339), Stale: now.Sub(at) > doctorStaleAfter, Checks: lines}
	}
	return out, rows.Err()
}
