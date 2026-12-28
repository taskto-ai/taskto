package nodemodels

import (
	"errors"
	"net/http"
)

const IdentityHeader = "X-Taskto-Identity"

type List struct {
	Program Program `json:"program"`
	Models  []Model `json:"models"`
}

type Model struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Context    *int64 `json:"context"`
	ContextMax *int64 `json:"context_max"`
	Tools      *bool  `json:"tools"`
	Images     *bool  `json:"images"`
}

type Refusal struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

var (
	errInvalid  = errors.New("invalid request")
	errOff      = errors.New("no model address is set on this computer: taskto node model set sets one there")
	errOwnPort  = errors.New("the model address on this computer is one of the node's own ports")
	errMissing  = errors.New("the program on this computer does not offer that model")
	errPaused   = errors.New("this computer is paused: resume it there")
	errUnsafe   = errors.New("this computer's account can act as an administrator, or could not be checked")
	errBusy     = errors.New("this computer is answering as many model calls as it takes at once")
	errClosing  = errors.New("the node on this computer is stopping or about to update")
	errTooLarge = errors.New("the request is too large")
	errSilent   = errors.New("no program answers at the model address of this computer")
	errProgram  = errors.New("the program refused or failed: its own words are in this computer's log")
	errKey      = errors.New("the program asks for a key, or refused the one set on this computer")
	errRedirect = errors.New("the program answered with a redirect, which is never followed")
	errReply    = errors.New("the program's answer was not valid")
	errLong     = errors.New("the program's answer was too large")
	errSlow     = errors.New("the program took too long")
)

var refusals = []struct {
	err    error
	code   string
	status int
}{
	{errInvalid, "invalid", http.StatusBadRequest},
	{errOff, "model_off", http.StatusForbidden},
	{errOwnPort, "model_address", http.StatusForbidden},
	{errMissing, "model_unknown", http.StatusNotFound},
	{errPaused, "paused", http.StatusConflict},
	{errUnsafe, "unsafe_account", http.StatusConflict},
	{errBusy, "model_busy", http.StatusConflict},
	{errClosing, "closing", http.StatusConflict},
	{errTooLarge, "too_large", http.StatusRequestEntityTooLarge},
	{errSilent, "program_unreachable", http.StatusBadGateway},
	{errProgram, "program_failed", http.StatusBadGateway},
	{errKey, "program_key", http.StatusBadGateway},
	{errRedirect, "program_redirect", http.StatusBadGateway},
	{errReply, "program_reply", http.StatusBadGateway},
	{errLong, "program_too_large", http.StatusBadGateway},
	{errSlow, "program_timeout", http.StatusGatewayTimeout},
}
