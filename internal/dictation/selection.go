package dictation

import (
	"log/slog"

	"taskto.ai/taskto/internal/localmodel"
)

const LocalOff = "off"

func (s *Service) selected() Local {
	s.localMu.RLock()
	defer s.localMu.RUnlock()
	return s.local
}

func (s *Service) modelEngine(model string) (Local, bool) {
	if e, ok := s.locals[model]; ok {
		return e, true
	}
	if s.newLocal == nil {
		return nil, false
	}
	e, err := s.newLocal(model)
	if err != nil {
		slog.Error("dictation: no local speech model", "model", model, "err", err)
		return nil, false
	}
	s.locals[model] = e
	return e, true
}

func (s *Service) SetLocal(model string) {
	s.localMu.Lock()
	defer s.localMu.Unlock()
	if model == LocalOff {
		s.local = nil
		return
	}
	if s.local != nil && s.local.Model() == model {
		return
	}
	e, ok := s.modelEngine(model)
	if !ok {
		return
	}
	s.local = e
	e.Warm()
}

func (s *Service) WarmLocal() {
	if e := s.selected(); e != nil {
		e.Warm()
	}
}

type sized interface{ Size() int64 }

func (s *Service) LocalModels() []localmodel.Info {
	s.localMu.Lock()
	defer s.localMu.Unlock()
	var out []localmodel.Info
	for _, model := range Models {
		e, ok := s.modelEngine(model)
		if !ok {
			continue
		}
		st := e.State()
		info := localmodel.Info{
			Model: model, State: st.State, Progress: st.Progress, ErrorCode: st.ErrorCode, ErrorParams: st.ErrorParams,
		}
		if z, ok := e.(sized); ok {
			info.SizeBytes = z.Size()
		}
		out = append(out, info)
	}
	return out
}
