package nodeterminals

import (
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/ptyio"
	"taskto.ai/taskto/internal/shellterm"
)

const (
	IdentityHeader = "X-Taskto-Identity"
	StartHeader    = "X-Taskto-Start"

	Home       = "home"
	KindShell  = "shell"
	KindSignIn = "sign_in"

	Lease      = 2 * time.Minute
	OutputWait = 25 * time.Second

	bodyLimit = 4 << 10
)

const (
	EndedOff     shellterm.Reason = "off"
	EndedLease   shellterm.Reason = "lease"
	EndedNoGrant shellterm.Reason = "no_grant"
	EndedRemoved shellterm.Reason = "removed"
)

type List struct {
	On        bool   `json:"on"`
	Terminals []Info `json:"terminals"`
}

type Info struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	AgeSeconds int64  `json:"age_seconds"`
}

type OpenRequest struct {
	User   int64   `json:"user"`
	Kind   string  `json:"kind"`
	Folder string  `json:"folder"`
	CLI    *string `json:"cli,omitempty"`
	Slot   *int64  `json:"slot,omitempty"`
	Cols   uint16  `json:"cols"`
	Rows   uint16  `json:"rows"`
}

type OpenReply struct {
	ID string `json:"id"`
}

type InputReply struct {
	Seq   int64 `json:"seq"`
	Taken int   `json:"taken"`
}

type ResizeRequest struct {
	User int64  `json:"user"`
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

type CloseRequest struct {
	User int64 `json:"user"`
}

type CloseReply struct {
	Reason shellterm.Reason `json:"reason"`
}

type Refusal struct {
	Error  string           `json:"error"`
	Code   string           `json:"code"`
	Reason shellterm.Reason `json:"reason,omitempty"`
	Seq    *int64           `json:"seq,omitempty"`
}

var (
	errBusy     = errors.New("the computer is about to update its program")
	errInvalid  = errors.New("invalid request")
	errMissing  = errors.New("no such terminal")
	errOff      = errors.New("terminals are off on this computer: taskto node terminal on turns them on there")
	errPaused   = errors.New("this computer is paused: resume it there")
	errUnsafe   = errors.New("this computer's account can act as an administrator, or could not be checked")
	errSequence = errors.New("that input is out of sequence")
)

var refusals = []struct {
	err    error
	code   string
	status int
}{
	{errInvalid, "invalid", http.StatusBadRequest},
	{ptyio.ErrSize, "invalid", http.StatusBadRequest},
	{shellterm.ErrInput, "invalid", http.StatusBadRequest},
	{shellterm.ErrCommand, "invalid", http.StatusBadRequest},
	{errOff, "terminals_off", http.StatusForbidden},
	{shellterm.ErrRoot, "root", http.StatusForbidden},
	{errMissing, "not_found", http.StatusNotFound},
	{shellterm.ErrFolderGone, "folder_gone", http.StatusNotFound},
	{errSequence, "sequence", http.StatusConflict},
	{shellterm.ErrCursor, "cursor", http.StatusConflict},
	{shellterm.ErrLimit, "limit", http.StatusConflict},
	{shellterm.ErrClosed, "closed", http.StatusConflict},
	{errBusy, "busy", http.StatusConflict},
	{errPaused, "paused", http.StatusConflict},
	{errUnsafe, "unsafe_account", http.StatusConflict},
	{shellterm.ErrEnded, "ended", http.StatusGone},
	{shellterm.ErrKind, "kind_unsupported", http.StatusNotImplemented},
	{ptyio.ErrUnsupported, "unsupported", http.StatusNotImplemented},
	{shellterm.ErrStart, "not_started", http.StatusInternalServerError},
}
