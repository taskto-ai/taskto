package speech

import (
	"log/slog"

	"taskto.ai/taskto/internal/localmodel"
)

const LocalOff = "off"

func (s *Service) selected() Engine {
	s.localMu.RLock()
	defer s.localMu.RUnlock()
	return s.local
}

func (s *Service) modelEngine(model string) (Engine, bool) {
	if e, ok := s.locals[model]; ok {
		return e, true
	}
	if s.newLocal == nil || model != ModelSupertonic {
		return nil, false
	}
	e, err := s.newLocal(model)
	if err != nil {
		slog.Error("speech: no local voice", "model", model, "err", err)
		return nil, false
	}
	s.locals[model] = e
	return e, true
}

type warmer interface{ Warm() }

func (s *Service) SetLocal(model string) {
	s.localMu.Lock()
	defer s.localMu.Unlock()
	if model == LocalOff {
		s.local = nil
		return
	}
	e, ok := s.modelEngine(model)
	if !ok || s.local == e {
		return
	}
	s.local = e
	if w, ok := e.(warmer); ok {
		w.Warm()
	}
}

func (s *Service) WarmLocal() {
	if w, ok := s.selected().(warmer); ok {
		w.Warm()
	}
}

func (s *Service) LocalModels() []localmodel.Info {
	s.localMu.Lock()
	defer s.localMu.Unlock()
	e, ok := s.modelEngine(ModelSupertonic)
	if !ok {
		return nil
	}
	le, ok := e.(*LocalEngine)
	if !ok {
		return nil
	}
	st := le.State()
	return []localmodel.Info{{
		Model: ModelSupertonic, SizeBytes: le.total, State: st.State, Progress: st.Progress,
		ErrorCode: st.ErrorCode, ErrorParams: st.ErrorParams,
	}}
}
