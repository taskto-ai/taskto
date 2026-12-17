//go:build !unix

package cliworker

import (
	"context"
	"io"

	"taskto.ai/taskto/internal/cliowner"
)

func (ns *nodeState) loadUploads() error { return nil }

func (ns *nodeState) dropConversationUploads(int64) {}

func (n nodeFiles) UploadStart(context.Context, cliowner.Account, int64, UploadSpec) (UploadState, error) {
	return UploadState{}, ErrUnavailable
}

func (n nodeFiles) UploadAppend(context.Context, cliowner.Account, int64, string, ContentRange, io.Reader) (UploadProgress, error) {
	return UploadProgress{}, ErrUnavailable
}

func (n nodeFiles) UploadFinish(context.Context, cliowner.Account, int64, string) (FileState, error) {
	return FileState{}, ErrUnavailable
}
