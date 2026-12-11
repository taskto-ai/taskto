package hostreport

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"
)

const (
	FileName       = "report.json"
	MaxBytes       = 4096
	Version        = 1
	StaleAfter     = time.Hour
	MaxClockAhead  = 5 * time.Minute
	maxInteger     = 1<<53 - 1
	collectedForm  = "2006-01-02T15:04:05Z"
	collectedWidth = len(collectedForm)
)

type State string

const (
	StateCurrent     State = "current"
	StateStale       State = "stale"
	StateMissing     State = "missing"
	StateInvalid     State = "invalid"
	StateUnavailable State = "unavailable"
)

type Archives struct {
	Count        int64
	Bytes        int64
	PartialCount int64
	PartialBytes int64
}

type Filesystem struct {
	TotalBytes     int64
	AvailableBytes int64
}

type Report struct {
	Collected         time.Time
	Archives          *Archives
	ArchiveFilesystem *Filesystem
	DockerImagesBytes *int64
}

type Result struct {
	State  State
	Report *Report
}

var errInvalid = errors.New("the host report is not valid")

var integerForm = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

func Parse(data []byte) (Report, error) {
	if len(data) > MaxBytes || !utf8.Valid(data) || !json.Valid(data) {
		return Report{}, errInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out Report
	var version, collected bool
	err := readObject(dec, func(key string) error {
		switch key {
		case "version":
			n, err := readInteger(dec)
			if err != nil || n != Version {
				return errInvalid
			}
			version = true
			return nil
		case "collected":
			at, err := readCollected(dec)
			if err != nil {
				return err
			}
			out.Collected, collected = at, true
			return nil
		case "archives":
			a, err := readArchives(dec)
			out.Archives = a
			return err
		case "archive_filesystem":
			f, err := readFilesystem(dec)
			out.ArchiveFilesystem = f
			return err
		case "docker_images_bytes":
			n, err := readInteger(dec)
			out.DockerImagesBytes = &n
			return err
		}
		return errInvalid
	})
	if err != nil || !version || !collected {
		return Report{}, errInvalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return Report{}, errInvalid
	}
	return out, nil
}

func Classify(r Report, now time.Time) Result {
	age := now.Sub(r.Collected)
	switch {
	case age < -MaxClockAhead:
		return Result{State: StateInvalid}
	case age > StaleAfter:
		return Result{State: StateStale, Report: &r}
	}
	return Result{State: StateCurrent, Report: &r}
}

func readObject(dec *json.Decoder, field func(key string) error) error {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errInvalid
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return errInvalid
		}
		seen[key] = true
		if err := field(key); err != nil {
			return errInvalid
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return errInvalid
	}
	return nil
}

func readInteger(dec *json.Decoder) (int64, error) {
	tok, err := dec.Token()
	if err != nil {
		return 0, errInvalid
	}
	num, ok := tok.(json.Number)
	if !ok || !integerForm.MatchString(num.String()) {
		return 0, errInvalid
	}
	n, err := strconv.ParseInt(num.String(), 10, 64)
	if err != nil || n > maxInteger {
		return 0, errInvalid
	}
	return n, nil
}

func readCollected(dec *json.Decoder) (time.Time, error) {
	tok, err := dec.Token()
	text, ok := tok.(string)
	if err != nil || !ok || len(text) != collectedWidth {
		return time.Time{}, errInvalid
	}
	at, err := time.Parse(collectedForm, text)
	if err != nil || at.Format(collectedForm) != text {
		return time.Time{}, errInvalid
	}
	return at.UTC(), nil
}

func readArchives(dec *json.Decoder) (*Archives, error) {
	var a Archives
	seen := 0
	err := readObject(dec, func(key string) error {
		var dst *int64
		switch key {
		case "count":
			dst = &a.Count
		case "bytes":
			dst = &a.Bytes
		case "partial_count":
			dst = &a.PartialCount
		case "partial_bytes":
			dst = &a.PartialBytes
		default:
			return errInvalid
		}
		n, err := readInteger(dec)
		*dst = n
		seen++
		return err
	})
	if err != nil || seen != 4 {
		return nil, errInvalid
	}
	return &a, nil
}

func readFilesystem(dec *json.Decoder) (*Filesystem, error) {
	var f Filesystem
	seen := 0
	err := readObject(dec, func(key string) error {
		var dst *int64
		switch key {
		case "total_bytes":
			dst = &f.TotalBytes
		case "available_bytes":
			dst = &f.AvailableBytes
		default:
			return errInvalid
		}
		n, err := readInteger(dec)
		*dst = n
		seen++
		return err
	})
	if err != nil || seen != 2 || f.TotalBytes < 1 || f.AvailableBytes > f.TotalBytes {
		return nil, errInvalid
	}
	return &f, nil
}
