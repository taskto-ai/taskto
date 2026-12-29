package cliworker

import "taskto.ai/taskto/internal/secretscan"

const MaxSecretFindings = 5

type FilesChange struct {
	Space   int64  `json:"space"`
	Path    string `json:"path"`
	Outcome string `json:"outcome"`
	To      string `json:"to,omitempty"`
	Code    string `json:"code,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Version string `json:"version,omitempty"`

	SecretFindings []secretscan.Finding `json:"secret_findings,omitempty"`
}

type FilesSkip struct {
	Space  int64  `json:"space,omitempty"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type FilesSummary struct {
	Unavailable string        `json:"unavailable,omitempty"`
	Changes     []FilesChange `json:"changes,omitempty"`
	Skipped     []FilesSkip   `json:"skipped,omitempty"`
	LeftOut     []FilesSkip   `json:"left_out,omitempty"`
	More        int           `json:"more,omitempty"`
}

func (s FilesSummary) Empty() bool {
	return s.Unavailable == "" && len(s.Changes) == 0 && len(s.Skipped) == 0 && len(s.LeftOut) == 0 && s.More == 0
}

func CheckFilesPath(p string) error { return checkFilePath(p) }
