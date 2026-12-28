package computermodels

import (
	"encoding/json"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/nodemodels"
)

type Failure string

const (
	Offline     Failure = "computer_model_offline"
	Paused      Failure = "computer_model_paused"
	Unsafe      Failure = "computer_model_unsafe"
	Off         Failure = "computer_model_off"
	Busy        Failure = "computer_model_busy"
	Refused     Failure = "computer_model_refused"
	Missing     Failure = "computer_model_missing"
	Unsupported Failure = "computer_model_unsupported"
	Program     Failure = "computer_model_program"
	Key         Failure = "computer_model_key"
	Slow        Failure = "computer_model_slow"
	TooLarge    Failure = "computer_model_too_large"
	Cut         Failure = "computer_model_cut"
	Failed      Failure = "computer_model_failed"
)

var said = map[Failure]string{
	Offline:     "the computer with this model isn't connected",
	Paused:      "the computer with this model is paused",
	Unsafe:      "the computer refuses new work because of what its account may do",
	Off:         "no model address is set at the computer",
	Busy:        "the computer is answering other calls",
	Refused:     "this conversation can't use that computer's model",
	Missing:     "the computer doesn't have this model",
	Unsupported: "the computer's taskto offers no models",
	Program:     "the program with the models doesn't answer on the computer",
	Key:         "the program with the models refused its key",
	Slow:        "the model took too long",
	TooLarge:    "the conversation or the reply is too large for the computer",
	Cut:         "connection lost before the reply's end",
	Failed:      "the model on the computer failed",
}

func Failures() []Failure {
	return []Failure{Offline, Paused, Unsafe, Off, Busy, Refused, Missing, Unsupported, Program, Key, Slow, TooLarge, Cut, Failed}
}

func (f Failure) message() string { return string(f) + ": " + said[f] }

var nodeCodes = map[string]Failure{
	"model_off":           Off,
	"model_address":       Off,
	"model_unknown":       Missing,
	"paused":              Paused,
	"unsafe_account":      Unsafe,
	"model_busy":          Busy,
	"closing":             Offline,
	"too_large":           TooLarge,
	"program_too_large":   TooLarge,
	"program_unreachable": Program,
	"program_key":         Key,
	"program_timeout":     Slow,
}

func codeOf(err error) Failure {
	switch {
	case errors.Is(err, nodemodels.ErrOffline):
		return Offline
	case errors.Is(err, nodemodels.ErrUnsupported):
		return Unsupported
	case errors.Is(err, nodemodels.ErrCut):
		return Cut
	}
	if f, found := nodeCodes[nodemodels.Code(err)]; found {
		return f
	}
	return Failed
}

type refusal struct {
	Error failure `json:"error"`
}

type failure struct {
	Code    Failure `json:"code"`
	Message string  `json:"message"`
}

func refuse(w http.ResponseWriter, status int, code Failure) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(refusal{Error: failure{Code: code, Message: code.message()}})
}
