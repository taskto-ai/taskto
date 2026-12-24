package restoreverify

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/scim"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/whiteboard"
)

const DefaultSample = 20

type Options struct {
	Sample        int
	RequireSealed bool
}

type Verifier struct {
	opts   Options
	report Report
	ran    bool
}

func New(opts Options) *Verifier {
	if opts.Sample <= 0 {
		opts.Sample = DefaultSample
	}
	return &Verifier{opts: opts}
}

func (v *Verifier) Hook() backup.After { return v.run }

func (v *Verifier) Report() (Report, bool) { return v.report, v.ran }

func (v *Verifier) run(ctx context.Context, e backup.Extracted) error {
	v.ran = true
	v.report = Report{Format: ReportFormat}
	v.add(Step{Code: CodeExtract, Result: Pass, DurationMS: millis(e.Extract), Counts: map[string]int64{"databases": int64(len(e.Databases))}})

	dbs := make([]*sql.DB, 0, len(e.Databases))
	names := make([]string, 0, len(e.Databases))
	var server *sql.DB
	for _, name := range e.Databases {
		d, err := openReadOnly(filepath.Join(e.DataDir, filepath.FromSlash(name)))
		if err != nil {
			continue
		}
		defer d.Close()
		dbs = append(dbs, d)
		names = append(names, name)
		if name == db.FileName {
			server = d
		}
	}
	opened := len(dbs) == len(e.Databases)

	v.timed(CodeIntegrity, func() (Result, map[string]int64) {
		bad := int64(len(e.Databases) - len(dbs))
		for _, d := range dbs {
			if !integrityOK(ctx, d) {
				bad++
			}
		}
		return passIf(bad == 0), map[string]int64{"databases": int64(len(e.Databases)), "failed": bad}
	})
	v.timed(CodeForeignKeys, func() (Result, map[string]int64) {
		bad := int64(len(e.Databases) - len(dbs))
		for _, d := range dbs {
			if !foreignKeysOK(ctx, d) {
				bad++
			}
		}
		return passIf(bad == 0), map[string]int64{"databases": int64(len(e.Databases)), "failed": bad}
	})
	v.timed(CodeSchemaVersion, func() (Result, map[string]int64) {
		if server == nil {
			return Skipped, nil
		}
		have, want, err := db.SchemaVersions(ctx, server)
		if err != nil || have > want {
			return Fail, map[string]int64{"newer": 1}
		}
		return Pass, map[string]int64{"newer": 0}
	})
	v.timed(CodeSealedValues, func() (Result, map[string]int64) { return v.sealed(ctx, e.DataDir, server) })
	v.timed(CodeRowCounts, func() (Result, map[string]int64) {
		if e.Tables == nil {
			return Skipped, map[string]int64{"archive_has_counts": 0}
		}
		return compareCounts(ctx, e.Tables, names, dbs, opened)
	})

	var spaces []spaceRef
	if server != nil {
		spaces = sampleSpaces(ctx, server, v.opts.Sample)
	}
	v.timed(CodeRepositories, func() (Result, map[string]int64) {
		if server == nil {
			return Skipped, nil
		}
		c := map[string]int64{"sampled": int64(len(spaces))}
		for _, sp := range spaces {
			check, err := knowledge.CheckBlobs(ctx, e.DataDir, sp.workspace, sp.id)
			switch {
			case err != nil:
				c["failed"]++
			case !check.Present && hasIndexedDocuments(ctx, server, sp.id):
				c["missing"]++
			case !check.Present:
				c["absent"]++
			default:
				c["opened"]++
				c["blobs"] += int64(check.Blobs)
				c["bad_blobs"] += int64(check.Bad)
				if check.HeadBroken {
					c["bad_heads"]++
				}
			}
		}
		return passIf(c["failed"]+c["missing"]+c["bad_blobs"]+c["bad_heads"] == 0), c
	})
	v.timed(CodeLargeObjects, func() (Result, map[string]int64) {
		if server == nil {
			return Skipped, nil
		}
		c := map[string]int64{"sampled": int64(len(spaces))}
		for _, sp := range spaces {
			check, err := knowledge.CheckLargeObjects(ctx, e.DataDir, sp.workspace, sp.id)
			switch {
			case err != nil:
				c["failed"]++
			case check.Present:
				c["pointers"] += int64(check.Pointers)
				c["bad_objects"] += int64(check.Bad)
			}
		}
		return passIf(c["failed"]+c["bad_objects"] == 0), c
	})
	v.timed(CodeBoardImages, func() (Result, map[string]int64) {
		if server == nil {
			return Skipped, nil
		}
		return boardImages(ctx, server, e.DataDir)
	})
	v.timed(CodeSearchIndex, func() (Result, map[string]int64) {
		if server == nil {
			return Skipped, nil
		}
		return searchIndex(ctx, server)
	})

	v.settle()
	return ctx.Err()
}

func (v *Verifier) Record(code Code, result Result, took time.Duration, counts map[string]int64) {
	if !v.ran {
		return
	}
	v.add(Step{Code: code, Result: result, DurationMS: millis(took), Counts: counts})
	v.settle()
}

func (v *Verifier) Warn(code string, count int64) {
	if !v.ran || count <= 0 {
		return
	}
	v.report.Warnings = append(v.report.Warnings, Warning{Code: code, Count: count})
}

func (v *Verifier) settle() {
	v.report.OK = v.report.Failed() == 0
	if v.opts.RequireSealed {
		if s, ok := v.report.Step(CodeSealedValues); ok && s.Result == Unreadable {
			v.report.OK = false
		}
	}
	var total int64
	for _, s := range v.report.Steps {
		total += s.DurationMS
	}
	v.report.TotalMS = total
}

func (v *Verifier) add(s Step) { v.report.Steps = append(v.report.Steps, s) }

func (v *Verifier) timed(code Code, f func() (Result, map[string]int64)) {
	started := time.Now()
	result, counts := f()
	v.add(Step{Code: code, Result: result, DurationMS: millis(time.Since(started)), Counts: counts})
}

func passIf(ok bool) Result {
	if ok {
		return Pass
	}
	return Fail
}

func openReadOnly(p string) (*sql.DB, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&_pragma=busy_timeout(10000)"}
	d, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	return d, nil
}

func integrityOK(ctx context.Context, d *sql.DB) bool {
	rows, err := d.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return false
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil || line != "ok" {
			return false
		}
		n++
	}
	return rows.Err() == nil && n == 1
}

func foreignKeysOK(ctx context.Context, d *sql.DB) bool {
	rows, err := d.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return false
	}
	defer rows.Close()
	return !rows.Next() && rows.Err() == nil
}

func (v *Verifier) sealed(ctx context.Context, dataDir string, server *sql.DB) (Result, map[string]int64) {
	if server == nil {
		return Skipped, nil
	}
	key, err := serverkey.LoadExisting(dataDir)
	if err != nil {
		key = nil
	}
	probes := []func(context.Context, *sql.DB, *serverkey.Key) (serverkey.Probe, error){
		providers.SealedProbe, integrations.SealedProbe, auth.SSOSealedProbe, scim.SealedProbe,
	}
	var opened, unreadable, absent int64
	for _, probe := range probes {
		p, err := probe(ctx, server, key)
		switch {
		case noSuchTable(err):
			absent++
		case err != nil:
			unreadable++
		case !p.Found:
			absent++
		case p.Opened:
			opened++
		default:
			unreadable++
		}
	}
	c := map[string]int64{"opened": opened, "unreadable": unreadable, "families_without_values": absent}
	switch {
	case unreadable > 0:
		return Unreadable, c
	case opened == 0:
		return Skipped, c
	}
	return Pass, c
}

func compareCounts(ctx context.Context, want map[string]map[string]int64, names []string, dbs []*sql.DB, opened bool) (Result, map[string]int64) {
	c := map[string]int64{"tables": 0, "mismatched": 0, "uncounted_databases": 0}
	if !opened {
		c["mismatched"]++
	}
	for i, name := range names {
		expected, ok := want[name]
		if !ok {
			c["uncounted_databases"]++
			continue
		}
		tables, err := backup.TableNames(ctx, dbs[i])
		if err != nil {
			c["mismatched"]++
			continue
		}
		for _, t := range tables {
			if _, known := expected[t]; !known {
				c["mismatched"]++
			}
		}
		for t, n := range expected {
			c["tables"]++
			var got int64
			if !slices.Contains(tables, t) || dbs[i].QueryRowContext(ctx, `SELECT count(*) FROM `+backup.QuoteIdent(t)).Scan(&got) != nil || got != n {
				c["mismatched"]++
			}
		}
	}
	switch {
	case c["mismatched"] > 0:
		return Fail, c
	case c["uncounted_databases"] > 0:
		return Skipped, c
	}
	return Pass, c
}

func noSuchTable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table")
}

func hasIndexedDocuments(ctx context.Context, server *sql.DB, space int64) bool {
	var one int
	err := server.QueryRowContext(ctx, `SELECT 1 FROM search_docs WHERE space_id = ? LIMIT 1`, space).Scan(&one)
	switch {
	case err == nil:
		return true
	case errors.Is(err, sql.ErrNoRows), noSuchTable(err):
		return false
	}
	return true
}

type spaceRef struct{ workspace, id int64 }

func sampleSpaces(ctx context.Context, server *sql.DB, n int) []spaceRef {
	rows, err := server.QueryContext(ctx, `SELECT workspace_id, id FROM spaces ORDER BY id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var all []spaceRef
	for rows.Next() {
		var s spaceRef
		if err := rows.Scan(&s.workspace, &s.id); err != nil {
			return nil
		}
		all = append(all, s)
	}
	if len(all) <= n {
		return all
	}
	out := make([]spaceRef, 0, n)
	for i := range n {
		out = append(out, all[i*len(all)/n])
	}
	return out
}

func boardImages(ctx context.Context, server *sql.DB, dataDir string) (Result, map[string]int64) {
	check, err := whiteboard.CheckImages(ctx, server, dataDir)
	if noSuchTable(err) {
		return Skipped, map[string]int64{"images": 0, "absent": 1}
	}
	c := map[string]int64{"images": check.Images, "missing": check.Missing, "wrong_size": check.WrongSize, "unneeded": check.Unneeded, "failed": 0}
	if err != nil {
		c["failed"] = 1
	}
	return passIf(c["failed"]+c["missing"]+c["wrong_size"] == 0), c
}

func searchIndex(ctx context.Context, server *sql.DB) (Result, map[string]int64) {
	var rowid int64
	var title, path string
	err := server.QueryRowContext(ctx, `SELECT rowid, title, path FROM search_fts ORDER BY rowid LIMIT 1`).Scan(&rowid, &title, &path)
	if errors.Is(err, sql.ErrNoRows) {
		return Skipped, map[string]int64{"indexed": 0}
	}
	if noSuchTable(err) {
		return Skipped, map[string]int64{"indexed": 0, "absent": 1}
	}
	if err != nil {
		return Fail, map[string]int64{"opened": 0}
	}
	term := firstTerm(title)
	if term == "" {
		term = firstTerm(path)
	}
	if term == "" {
		return Skipped, map[string]int64{"indexed": 1, "term": 0}
	}
	var one int
	err = server.QueryRowContext(ctx, `SELECT 1 FROM search_fts WHERE rowid = ? AND search_fts MATCH ?`, rowid, `"`+term+`"`).Scan(&one)
	if err != nil {
		return Fail, map[string]int64{"indexed": 1, "term": 1, "matched": 0}
	}
	return Pass, map[string]int64{"indexed": 1, "term": 1, "matched": 1}
}

func firstTerm(s string) string {
	field := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	for _, f := range field {
		if len([]rune(f)) >= 2 {
			return f
		}
	}
	return ""
}
