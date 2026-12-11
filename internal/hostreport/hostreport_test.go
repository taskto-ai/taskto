package hostreport

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const full = `{"version":1,"collected":"2026-12-10T12:00:00Z","archives":{"count":3,"bytes":1234567890,"partial_count":1,"partial_bytes":42},"archive_filesystem":{"total_bytes":107374182400,"available_bytes":53687091200},"docker_images_bytes":4186000000}` + "\n"

var collected = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func TestAFullReportIsReadWithEveryFieldTyped(t *testing.T) {
	r, err := Parse([]byte(full))
	if err != nil {
		t.Fatal(err)
	}
	if !r.Collected.Equal(collected) || r.Collected.Location() != time.UTC {
		t.Errorf("collected %v", r.Collected)
	}
	if r.Archives == nil || *r.Archives != (Archives{Count: 3, Bytes: 1234567890, PartialCount: 1, PartialBytes: 42}) {
		t.Errorf("archives %+v", r.Archives)
	}
	if r.ArchiveFilesystem == nil || *r.ArchiveFilesystem != (Filesystem{TotalBytes: 107374182400, AvailableBytes: 53687091200}) {
		t.Errorf("filesystem %+v", r.ArchiveFilesystem)
	}
	if r.DockerImagesBytes == nil || *r.DockerImagesBytes != 4186000000 {
		t.Errorf("images %v", r.DockerImagesBytes)
	}
}

func TestAReportWithNothingMeasuredIsStillAReportAndLeavesEveryPartUnknown(t *testing.T) {
	r, err := Parse([]byte(`{"version":1,"collected":"2026-12-10T12:00:00Z"}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Archives != nil || r.ArchiveFilesystem != nil || r.DockerImagesBytes != nil {
		t.Fatalf("a part that was not written was invented: %+v", r)
	}
}

func TestZeroIsAMeasurementAndNotAnAbsence(t *testing.T) {
	r, err := Parse([]byte(`{"version":1,"collected":"2026-12-10T12:00:00Z","archives":{"count":0,"bytes":0,"partial_count":0,"partial_bytes":0},"docker_images_bytes":0}`))
	if err != nil || r.Archives == nil || r.DockerImagesBytes == nil {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestTheLargestIntegerIsReadAndOneMoreIsRefused(t *testing.T) {
	head := `{"version":1,"collected":"2026-12-10T12:00:00Z","docker_images_bytes":`
	if r, err := Parse([]byte(head + `9007199254740991}`)); err != nil || *r.DockerImagesBytes != 9007199254740991 {
		t.Fatalf("%v", err)
	}
	if _, err := Parse([]byte(head + `9007199254740992}`)); err == nil {
		t.Fatal("2^53 was accepted")
	}
}

func TestAReportThatBreaksTheFormatIsInvalidInWhole(t *testing.T) {
	const head = `{"version":1,"collected":"2026-12-10T12:00:00Z"`
	archives := func(inner string) string { return head + `,"archives":{` + inner + `}}` }
	const four = `"count":1,"bytes":2,"partial_count":0,"partial_bytes":0`
	cases := map[string]string{
		"empty":                      ``,
		"not an object":              `[]`,
		"a bare number":              `1`,
		"null":                       `null`,
		"a byte order mark":          "\xef\xbb\xbf" + head + `}`,
		"invalid utf-8":              head + `,"x":"` + "\xff" + `"}`,
		"trailing garbage":           head + `} x`,
		"a second object":            head + `}` + head + `}`,
		"truncated":                  head,
		"no version":                 `{"collected":"2026-12-10T12:00:00Z"}`,
		"no collected":               `{"version":1}`,
		"version two":                `{"version":2,"collected":"2026-12-10T12:00:00Z"}`,
		"version as text":            `{"version":"1","collected":"2026-12-10T12:00:00Z"}`,
		"version as a fraction":      `{"version":1.0,"collected":"2026-12-10T12:00:00Z"}`,
		"an unknown key":             head + `,"hostname":"box"}`,
		"an unknown nested key":      archives(four + `,"path":"/var/backups"`),
		"an unknown filesystem key":  head + `,"archive_filesystem":{"total_bytes":10,"available_bytes":1,"mount":"/"}}`,
		"a duplicate key":            head + `,"docker_images_bytes":1,"docker_images_bytes":2}`,
		"a duplicate version":        `{"version":1,"version":1,"collected":"2026-12-10T12:00:00Z"}`,
		"a duplicate nested key":     archives(four + `,"count":9`),
		"null where a number goes":   head + `,"docker_images_bytes":null}`,
		"a string where a number":    head + `,"docker_images_bytes":"5"}`,
		"a boolean for a number":     head + `,"docker_images_bytes":true}`,
		"an object for a number":     head + `,"docker_images_bytes":{}}`,
		"a negative number":          head + `,"docker_images_bytes":-1}`,
		"negative zero":              head + `,"docker_images_bytes":-0}`,
		"a fraction":                 head + `,"docker_images_bytes":1.5}`,
		"a fraction of zero":         head + `,"docker_images_bytes":1.0}`,
		"an exponent":                head + `,"docker_images_bytes":1e3}`,
		"a leading zero":             head + `,"docker_images_bytes":01}`,
		"a plus sign":                head + `,"docker_images_bytes":+1}`,
		"null archives":              head + `,"archives":null}`,
		"archives as a number":       head + `,"archives":5}`,
		"archives missing a field":   archives(`"count":1,"bytes":2,"partial_count":0`),
		"archives with no fields":    archives(``),
		"a negative archive count":   archives(`"count":-1,"bytes":2,"partial_count":0,"partial_bytes":0`),
		"null filesystem":            head + `,"archive_filesystem":null}`,
		"a filesystem of no blocks":  head + `,"archive_filesystem":{"total_bytes":0,"available_bytes":0}}`,
		"available above the total":  head + `,"archive_filesystem":{"total_bytes":10,"available_bytes":11}}`,
		"a filesystem without total": head + `,"archive_filesystem":{"available_bytes":1}}`,
		"a filesystem without avail": head + `,"archive_filesystem":{"total_bytes":10}}`,
		"a time with an offset":      `{"version":1,"collected":"2026-12-10T12:00:00+00:00"}`,
		"a time without the Z":       `{"version":1,"collected":"2026-12-10T12:00:00"}`,
		"a lower case z":             `{"version":1,"collected":"2026-12-10T12:00:00z"}`,
		"a time with a fraction":     `{"version":1,"collected":"2026-12-10T12:00:00.5Z"}`,
		"a time with a space":        `{"version":1,"collected":"2026-12-10 12:00:00Z"}`,
		"a date that does not exist": `{"version":1,"collected":"2026-02-30T12:00:00Z"}`,
		"an hour of twenty-five":     `{"version":1,"collected":"2026-12-10T25:00:00Z"}`,
		"a leap second":              `{"version":1,"collected":"2026-12-10T23:59:60Z"}`,
		"a time as a number":         `{"version":1,"collected":1796904000}`,
		"a time of a long year":      `{"version":1,"collected":"12026-12-10T12:00:00Z"}`,
		"a time with padding":        `{"version":1,"collected":" 2026-12-10T12:00:00Z"}`,
		"a time of one digit parts":  `{"version":1,"collected":"2026-1-1T1:00:00Z"}`,
		"a key spelt with an escape": `{"version":1,"collected":"2026-12-10T12:00:00Z","docker_images_bytes":1,"docker_images_bytes":2}`,
		"a comment":                  `{"version":1,/*x*/"collected":"2026-12-10T12:00:00Z"}`,
		"a trailing comma":           `{"version":1,"collected":"2026-12-10T12:00:00Z",}`,
		"too large by one byte":      head + `,"x":"` + strings.Repeat("a", MaxBytes) + `"}`,
	}
	for name, body := range cases {
		if _, err := Parse([]byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAnEscapedSpellingOfAKnownKeyIsTheKnownKey(t *testing.T) {
	r, err := Parse([]byte(`{"version":1,"collected":"2026-12-10T12:00:00Z","docker_images_bytes":7}`))
	if err != nil || r.DockerImagesBytes == nil || *r.DockerImagesBytes != 7 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestAFilesystemWithAllItsSpaceAvailableIsValid(t *testing.T) {
	r, err := Parse([]byte(`{"version":1,"collected":"2026-12-10T12:00:00Z","archive_filesystem":{"total_bytes":1,"available_bytes":1}}`))
	if err != nil || r.ArchiveFilesystem == nil {
		t.Fatalf("%v", err)
	}
}

func TestFreshnessIsAgainstTheServersClockWithTheDocumentedEdges(t *testing.T) {
	report := Report{Collected: collected}
	for name, c := range map[string]struct {
		now  time.Time
		want State
	}{
		"just collected":          {collected, StateCurrent},
		"fifteen minutes":         {collected.Add(15 * time.Minute), StateCurrent},
		"exactly one hour":        {collected.Add(time.Hour), StateCurrent},
		"one second over an hour": {collected.Add(time.Hour + time.Second), StateStale},
		"days":                    {collected.Add(72 * time.Hour), StateStale},
		"five minutes ahead":      {collected.Add(-5 * time.Minute), StateCurrent},
		"over five minutes ahead": {collected.Add(-5*time.Minute - time.Second), StateInvalid},
		"a year ahead":            {collected.Add(-365 * 24 * time.Hour), StateInvalid},
	} {
		got := Classify(report, c.now)
		if got.State != c.want {
			t.Errorf("%s: %s, want %s", name, got.State, c.want)
		}
		if (got.State == StateInvalid) != (got.Report == nil) {
			t.Errorf("%s: an invalid report was handed on, or a usable one dropped: %+v", name, got)
		}
	}
}

func TestTheByteCapIsEnforcedWhileReadingNotFromAClaimedSize(t *testing.T) {
	endless := readerOf(func() byte { return ' ' })
	if _, err := readLimited(endless); !errors.Is(err, errTooLarge) {
		t.Fatalf("an endless source: %v", err)
	}
	exact := strings.NewReader(strings.Repeat(" ", MaxBytes))
	if data, err := readLimited(exact); err != nil || len(data) != MaxBytes {
		t.Fatalf("exactly the cap: %d %v", len(data), err)
	}
	over := strings.NewReader(strings.Repeat(" ", MaxBytes+1))
	if _, err := readLimited(over); !errors.Is(err, errTooLarge) {
		t.Fatalf("one over: %v", err)
	}
}

type readerOf func() byte

func (f readerOf) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = f()
	}
	return len(p), nil
}
