package cliworker

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

type CollectedFile struct {
	Path    string
	ModTime time.Time
}

func ReadCollected(r io.Reader, lim FileLimits, fn func(CollectedFile, io.Reader) error) (CollectReport, error) {
	tr := tar.NewReader(r)
	seen := map[string]bool{}
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return CollectReport{}, ErrIncompleteCollect
		}
		if err != nil {
			return CollectReport{}, fmt.Errorf("%w: %w", ErrIncompleteCollect, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return CollectReport{}, fmt.Errorf("%w: entry %q isn't a regular file", ErrFilesInvalid, hdr.Name)
		}
		if hdr.Name == reportEntry {
			return readReport(tr, seen)
		}
		path, err := entryPath(hdr.Name)
		if err != nil || seen[path] {
			return CollectReport{}, fmt.Errorf("%w: entry %q", ErrFilesInvalid, hdr.Name)
		}
		seen[path] = true
		if len(seen) > lim.Files || hdr.Size < 0 || hdr.Size > lim.File {
			return CollectReport{}, fmt.Errorf("%w: entry %q", ErrFilesLimit, hdr.Name)
		}
		counted := &io.LimitedReader{R: tr, N: lim.File + 1}
		if err := fn(CollectedFile{Path: path, ModTime: hdr.ModTime}, counted); err != nil {
			return CollectReport{}, err
		}
		if _, err := io.Copy(io.Discard, counted); err != nil {
			return CollectReport{}, err
		}
		read := lim.File + 1 - counted.N
		if total += read; read > lim.File || total > lim.Bytes {
			return CollectReport{}, fmt.Errorf("%w: entry %q", ErrFilesLimit, hdr.Name)
		}
	}
}

var ErrIncompleteCollect = errors.New("the working folder's stream ended before its report")

var skipReasons = []SkipReason{SkipLink, SkipNotRegular, SkipHardLinked, SkipTooLarge, SkipOverCount, SkipOverTotal, SkipUnreadable, SkipBadName}

func readReport(r io.Reader, sent map[string]bool) (CollectReport, error) {
	var rep CollectReport
	dec := json.NewDecoder(io.LimitReader(r, maxManifest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rep); err != nil {
		return CollectReport{}, fmt.Errorf("%w: %w", ErrFilesInvalid, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return CollectReport{}, fmt.Errorf("%w: data after the report", ErrFilesInvalid)
	}
	paths := slices.Clone(rep.Gone)
	for _, s := range rep.Skipped {
		if !slices.Contains(skipReasons, s.Reason) {
			return CollectReport{}, fmt.Errorf("%w: skip reason %q", ErrFilesInvalid, s.Reason)
		}
		paths = append(paths, s.Path)
	}
	listed := map[string]bool{}
	for _, p := range paths {
		if err := checkFilePath(p); err != nil {
			return CollectReport{}, fmt.Errorf("%w: %w", ErrFilesInvalid, err)
		}
		if sent[p] {
			return CollectReport{}, fmt.Errorf("%w: %q is reported and sent", ErrFilesInvalid, p)
		}
		if listed[p] {
			return CollectReport{}, fmt.Errorf("%w: %q is reported twice", ErrFilesInvalid, p)
		}
		listed[p] = true
	}
	return rep, nil
}
