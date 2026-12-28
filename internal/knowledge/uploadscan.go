package knowledge

import (
	"context"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/secretscan"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

func (s *Store) SetUploadScan(mode func(ctx context.Context, sp access.Space) (secretscan.Mode, error)) {
	s.uploadScan = mode
}

func (s *Store) scanUpload(ctx context.Context, sp access.Space, name string, content []byte) ([]secretscan.Finding, error) {
	return s.scanUploadFrom(ctx, sp, name, func() ([]byte, error) { return content, nil })
}

func (s *Store) scanUploadFrom(ctx context.Context, sp access.Space, name string, read func() ([]byte, error)) ([]secretscan.Finding, error) {
	if s.uploadScan == nil || shapes.IsPath(name) {
		return nil, nil
	}
	mode, err := s.uploadScan(ctx, sp)
	if err != nil {
		return nil, err
	}
	if mode != secretscan.Warn && mode != secretscan.Block {
		return nil, nil
	}
	content, err := read()
	if err != nil {
		return nil, err
	}
	found := secretscan.Scan(content)
	if len(found) == 0 {
		return nil, nil
	}
	if mode == secretscan.Block {
		first := found[0]
		return nil, errorf(apierr.CodeUploadSecretFound, apierr.Params{"path": name, "kind": string(first.Kind), "line": first.Line},
			"%w: %s looks like it holds a secret (%s, line %d)", ErrSecretFound, name, first.Kind, first.Line)
	}
	return found, nil
}

func withFindings(res Result, err error, found []secretscan.Finding) (Result, error) {
	if err == nil {
		res.SecretFindings = found
	}
	return res, err
}
