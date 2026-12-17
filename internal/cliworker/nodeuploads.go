package cliworker

import (
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/cliowner"
)

func refuseUpload(rw http.ResponseWriter, err error) {
	var held *UploadOffsetError
	if !errors.As(err, &held) {
		refuseNode(rw, err)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusConflict)
	reply(rw, uploadRefusal{Error: ErrUploadOffset.Error(), Code: "upload_offset", Offset: &held.Held})
}

func uploadCopyAccount(r *http.Request, a cliowner.Account) cliowner.Account {
	a.CopyKey, a.CopyAdopt = r.Header.Get(copyKeyHeader), r.Header.Get(copyAdoptHeader) == "1"
	return a
}

func (s *nodeServer) uploadStart(rw http.ResponseWriter, r *http.Request, _ string) {
	a, conversation, ok := s.filesAccount(rw, r)
	if !ok {
		return
	}
	var spec UploadSpec
	if err := DecodeStrict(r.Body, NodeMaxUploadBody, &spec); err != nil {
		refuseNode(rw, badRequest{err})
		return
	}
	state, err := nodeFiles{s.w}.UploadStart(r.Context(), a, conversation, spec)
	if err != nil {
		refuseUpload(rw, err)
		return
	}
	reply(rw, state)
}

func (s *nodeServer) uploadAppend(rw http.ResponseWriter, r *http.Request, _ string) {
	a, conversation, ok := s.filesAccount(rw, r)
	if !ok {
		return
	}
	ranges := r.Header.Values("Content-Range")
	if len(ranges) != 1 {
		refuseNode(rw, badRequest{errors.New("invalid range")})
		return
	}
	rng, ok := ParseContentRange(ranges[0])
	if !ok || r.ContentLength != rng.Length() {
		refuseNode(rw, badRequest{errors.New("invalid range")})
		return
	}
	body := http.MaxBytesReader(rw, r.Body, rng.Length())
	progress, err := nodeFiles{s.w}.UploadAppend(r.Context(), a, conversation, r.PathValue("upload"), rng, body)
	if err != nil {
		refuseUpload(rw, err)
		return
	}
	reply(rw, progress)
}

func (s *nodeServer) uploadFinish(rw http.ResponseWriter, r *http.Request, _ string) {
	a, conversation, ok := s.filesAccount(rw, r)
	if !ok {
		return
	}
	state, err := nodeFiles{s.w}.UploadFinish(r.Context(), uploadCopyAccount(r, a), conversation, r.PathValue("upload"))
	if err != nil {
		refuseUpload(rw, err)
		return
	}
	reply(rw, state)
}
