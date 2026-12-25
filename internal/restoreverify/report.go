package restoreverify

import (
	"encoding/json"
	"io"
	"time"
)

const ReportFormat = 1

type Code string

const (
	CodeExtract       Code = "extract"
	CodeIntegrity     Code = "integrity"
	CodeForeignKeys   Code = "foreign_keys"
	CodeSchemaVersion Code = "schema_version"
	CodeSealedValues  Code = "sealed_values"
	CodeRowCounts     Code = "row_counts"
	CodeRepositories  Code = "repositories"
	CodeLargeObjects  Code = "large_objects"
	CodeBoardImages   Code = "whiteboard_images"
	CodeSearchIndex   Code = "search_index"
	CodeRemovalsLog   Code = "removals_log"
)

var Codes = []Code{
	CodeExtract, CodeIntegrity, CodeForeignKeys, CodeSchemaVersion, CodeSealedValues,
	CodeRowCounts, CodeRepositories, CodeLargeObjects, CodeBoardImages, CodeSearchIndex, CodeRemovalsLog,
}

type Result string

const (
	Pass       Result = "pass"
	Fail       Result = "fail"
	Skipped    Result = "skipped"
	Unreadable Result = "unreadable"
)

type Step struct {
	Code       Code             `json:"code"`
	Result     Result           `json:"result"`
	DurationMS int64            `json:"duration_ms"`
	Counts     map[string]int64 `json:"counts,omitempty"`
}

type Warning struct {
	Code  string `json:"code"`
	Count int64  `json:"count"`
}

type Report struct {
	Format   int       `json:"format"`
	OK       bool      `json:"ok"`
	TotalMS  int64     `json:"total_ms"`
	Steps    []Step    `json:"steps"`
	Warnings []Warning `json:"warnings,omitempty"`
}

func (r Report) Step(code Code) (Step, bool) {
	for _, s := range r.Steps {
		if s.Code == code {
			return s, true
		}
	}
	return Step{}, false
}

func (r Report) Failed() int {
	n := 0
	for _, s := range r.Steps {
		if s.Result == Fail {
			n++
		}
	}
	return n
}

func (r Report) Write(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func millis(d time.Duration) int64 { return d.Milliseconds() }
