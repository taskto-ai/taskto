package cliworker

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

type CollectedFile struct {
	Path    string
	Size    int64
	ModTime time.Time
}

func ReadCollected(r io.Reader, lim FileLimits, fn func(CollectedFile, io.Reader) error) (CollectReport, error) {
	tr := tar.NewReader(r)
	seen := map[string]bool{}
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return CollectReport{}, ErrIncompleteCollect
		}
		if err != nil {
			return CollectReport{}, fmt.Errorf("%w: %w", ErrIncompleteCollect, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return CollectReport{}, fmt.Errorf("%w: entry %q isn't a regular file", ErrFilesInvalid, hdr.Name)
		}
		if hdr.Name == reportEntry {
			return readReport(tr)
		}
		path, err := entryPath(hdr.Name)
		if err != nil || seen[path] {
			return CollectReport{}, fmt.Errorf("%w: entry %q", ErrFilesInvalid, hdr.Name)
		}
		seen[path] = true
		if len(seen) > lim.Files || hdr.Size < 0 || hdr.Size > lim.File {
			return CollectReport{}, fmt.Errorf("%w: entry %q", ErrFilesLimit, hdr.Name)
		}
		counted := &countingReader{r: io.LimitReader(tr, lim.File+1)}
		if err := fn(CollectedFile{Path: path, Size: hdr.Size, ModTime: hdr.ModTime}, counted); err != nil {
			return CollectReport{}, err
		}
		if _, err := io.Copy(io.Discard, counted); err != nil {
			return CollectReport{}, err
		}
		if total += counted.n; counted.n > lim.File || total > lim.Bytes {
			return CollectReport{}, fmt.Errorf("%w: entry %q", ErrFilesLimit, hdr.Name)
		}
	}
}

var ErrIncompleteCollect = errors.New("the working folder's stream ended before its report")

func readReport(r io.Reader) (CollectReport, error) {
	var rep CollectReport
	dec := json.NewDecoder(io.LimitReader(r, maxManifest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rep); err != nil {
		return CollectReport{}, fmt.Errorf("%w: %w", ErrFilesInvalid, err)
	}
	for _, p := range rep.Gone {
		if err := checkFilePath(p); err != nil {
			return CollectReport{}, fmt.Errorf("%w: %w", ErrFilesInvalid, err)
		}
	}
	return rep, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}
