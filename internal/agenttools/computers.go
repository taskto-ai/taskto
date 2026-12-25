package agenttools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/nodefolders"
)

const (
	computerReadChunk  = 32 << 10
	computerWriteLimit = 512 << 10
)

type ComputerFolder struct {
	Computer     int64  `json:"computer"`
	ComputerName string `json:"computer_name"`
	Folder       string `json:"folder"`
	Label        string `json:"label"`
	Write        bool   `json:"write"`
	Online       bool   `json:"online"`
}

type ComputerFiles interface {
	ComputerFolders(ctx context.Context, user, workspace int64) ([]ComputerFolder, error)
	FolderAccess(ctx context.Context, user, workspace, node int64, folder string, write bool) (*nodefolders.Client, error)
}

type computerTarget struct {
	Computer int64  `json:"computer"`
	Folder   string `json:"folder"`
	Path     string `json:"path"`
}

func (s *Service) computers(c *call) (ComputerFiles, error) {
	if s.o.Computers == nil {
		return nil, &Refusal{Status: http.StatusConflict, Message: "paired computers are off on this server"}
	}
	if c.Assistant != nil {
		return nil, &Refusal{Status: http.StatusForbidden, Message: "assistant scope refused"}
	}
	return s.o.Computers, nil
}

func (s *Service) computerFolderTool(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct{}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	computers, err := s.computers(c)
	if err != nil {
		return nil, err
	}
	folders, err := computers.ComputerFolders(ctx, c.User, c.Workspace)
	if err != nil {
		return nil, err
	}
	if folders == nil {
		folders = []ComputerFolder{}
	}
	return map[string]any{"folders": folders}, nil
}

func (s *Service) computerClient(ctx context.Context, c *call, target computerTarget, write bool) (*nodefolders.Client, error) {
	computers, err := s.computers(c)
	if err != nil {
		return nil, err
	}
	if target.Computer <= 0 || !nodefolders.ValidID(target.Folder) {
		return nil, errNotFound
	}
	client, err := computers.FolderAccess(ctx, c.User, c.Workspace, target.Computer, target.Folder, write)
	if err != nil {
		return nil, computerRefusal(err)
	}
	return client, nil
}

func computerRefusal(err error) error {
	switch {
	case errors.Is(err, nodefolders.ErrWithdrawn), errors.Is(err, nodefolders.ErrFolderGone):
		return errNotFound
	case errors.Is(err, nodefolders.ErrReadOnly):
		return &Refusal{Status: http.StatusForbidden, Message: "this folder is shared read-only: the owner can share it for writing in Settings, Computers"}
	case errors.Is(err, nodefolders.ErrOffline):
		return &Refusal{Status: http.StatusServiceUnavailable, Message: "the computer isn't connected: ask the owner to check that it is on and online"}
	case errors.Is(err, nodefolders.ErrPaused):
		return &Refusal{Status: http.StatusConflict, Code: apierr.CodeNodePaused, Message: "the computer is paused by its owner: don't retry, ask them to resume it there"}
	case errors.Is(err, nodefolders.ErrUnsafeAccount):
		return &Refusal{Status: http.StatusConflict, Code: apierr.CodeNodeAccountUnsafe, Message: "the account on the computer can act as an administrator, or that could not be checked, so nothing new starts there: don't retry, ask its owner to look at the taskto app there, or to run taskto node doctor"}
	case errors.Is(err, nodefolders.ErrNotFound):
		return &Refusal{Status: http.StatusNotFound, Message: "no such file or folder in the shared folder"}
	case errors.Is(err, nodefolders.ErrOutside), errors.Is(err, nodefolders.ErrInvalid):
		return invalidf("the path must stay inside the shared folder, relative to it, with no .. or links out")
	case errors.Is(err, nodefolders.ErrExists):
		return &Refusal{Status: http.StatusConflict, Message: "the file is already there: pass overwrite to replace it"}
	case errors.Is(err, nodefolders.ErrStagingForeign):
		return &Refusal{Status: http.StatusConflict, Message: "this folder has a .taskto-uploads folder that is not the computer's own, so nothing can be written here until the owner renames or removes it"}
	case errors.Is(err, nodefolders.ErrNotFile), errors.Is(err, nodefolders.ErrNotDir):
		return invalidf("%v", err)
	case errors.Is(err, nodefolders.ErrDenied):
		return &Refusal{Status: http.StatusForbidden, Message: "the computer's own permissions refuse this"}
	case errors.Is(err, nodefolders.ErrChanged), errors.Is(err, nodefolders.ErrUploadHash), errors.Is(err, nodefolders.ErrUploadOffset):
		return &Refusal{Status: http.StatusConflict, Message: "the file changed while it was transferred: try again"}
	case errors.Is(err, nodefolders.ErrTooLarge), errors.Is(err, nodefolders.ErrBusy):
		return &Refusal{Status: http.StatusInsufficientStorage, Message: "the computer can't take this now"}
	}
	return &Refusal{Status: http.StatusBadGateway, Message: "the computer did not answer as expected"}
}

func (s *Service) listComputerFiles(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a computerTarget
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	client, err := s.computerClient(ctx, c, a, false)
	if err != nil {
		return nil, err
	}
	list, err := client.List(ctx, a.Folder, a.Path)
	if err != nil {
		return nil, computerRefusal(err)
	}
	_, out, err := fitting(len(list.Entries), func(n int) any {
		return map[string]any{"entries": list.Entries[:n], "truncated": list.Truncated || n < len(list.Entries)}
	})
	return out, err
}

func (s *Service) readComputerFile(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		computerTarget
		Offset int64 `json:"offset"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Path == "" || a.Offset < 0 {
		return nil, invalidf("path is the file inside the folder, and offset is not negative")
	}
	client, err := s.computerClient(ctx, c, a.computerTarget, false)
	if err != nil {
		return nil, err
	}
	part, err := client.Read(ctx, a.Folder, a.Path, a.Offset, computerReadChunk)
	if err != nil {
		return nil, computerRefusal(err)
	}
	text := validPrefix(part.Data)
	if bytes.IndexByte(text, 0) >= 0 || !utf8.Valid(text) || (len(text) == 0 && a.Offset < part.Size) {
		return nil, invalidf("this part of the file is not UTF-8 text, so it can't be read here")
	}
	out := map[string]any{"content": string(text), "size": part.Size}
	if next := a.Offset + int64(len(text)); next < part.Size {
		out["next_offset"] = next
	}
	return out, nil
}

func (s *Service) writeComputerFile(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	if !c.OnComputer {
		return nil, &Refusal{Status: http.StatusForbidden, Message: "files are written to a computer only in a conversation that runs on one of the owner's own computers, where the owner approves each write"}
	}
	var a struct {
		computerTarget
		Content   string `json:"content"`
		Overwrite bool   `json:"overwrite"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Path == "" || len(a.Content) > computerWriteLimit {
		return nil, invalidf("path is the file inside the folder, and content is at most %d KiB", computerWriteLimit>>10)
	}
	if c.Computer <= 0 || a.Computer != c.Computer {
		return nil, &Refusal{Status: http.StatusForbidden, Message: "files are written only to the computer this conversation runs on: another computer's folder can be read here, but written only in a conversation that runs there"}
	}
	client, err := s.computerClient(ctx, c, a.computerTarget, true)
	if err != nil {
		return nil, err
	}
	data := []byte(a.Content)
	state, err := client.Upload(ctx, a.Folder, a.Path, a.Overwrite, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, computerRefusal(err)
	}
	return map[string]any{"path": state.Path, "size": state.Size, "sha256": state.SHA256}, nil
}

func validPrefix(data []byte) []byte {
	for cut := 0; cut <= utf8.UTFMax-1 && cut <= len(data); cut++ {
		if utf8.Valid(data[:len(data)-cut]) {
			return data[:len(data)-cut]
		}
	}
	return data
}
