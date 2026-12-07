package localmodel

import "taskto.ai/taskto/internal/apierr"

type Info struct {
	Model       string        `json:"model"`
	SizeBytes   int64         `json:"size_bytes"`
	State       string        `json:"state"`
	Progress    float64       `json:"progress,omitempty"`
	ErrorCode   apierr.Code   `json:"error_code,omitempty"`
	ErrorParams apierr.Params `json:"error_params,omitempty"`
}

type Selector interface {
	SetLocal(model string)
	WarmLocal()
	LocalModels() []Info
}
