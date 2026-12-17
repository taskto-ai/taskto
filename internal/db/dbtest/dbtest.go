package dbtest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"modernc.org/sqlite"

	"taskto.ai/taskto/internal/db"
)

type unwrapper interface {
	Unwrap() driver.Conn
}

type restorer interface {
	NewRestore(srcURI string) (*sqlite.Backup, error)
}

type fileSettings struct {
	UserVersion   int
	ApplicationID int
	PageSize      int
	JournalMode   string
	Encoding      string
}

type migrated struct {
	image    []byte
	names    []string
	baseline fileSettings
}

var (
	buildMu       sync.Mutex
	built         *migrated
	buildTemplate = build
	beforeBackup  = func(string) {}
	afterRestore  = func() {}
)

func template(ctx context.Context) (*migrated, error) {
	buildMu.Lock()
	defer buildMu.Unlock()
	if built == nil {
		m, err := buildTemplate(ctx)
		if err != nil {
			return nil, err
		}
		built = m
	}
	return built, nil
}

func Migrate(ctx context.Context, sqlDB *sql.DB) ([]string, error) {
	fresh, err := isEmptyFile(ctx, sqlDB)
	if err != nil || !fresh {
		return db.Migrate(ctx, sqlDB)
	}
	tpl, err := template(ctx)
	if err != nil {
		return nil, err
	}
	current, err := readSettings(ctx, sqlDB)
	if err != nil {
		return nil, err
	}
	if current != tpl.baseline {
		return db.Migrate(ctx, sqlDB)
	}
	if err := restore(ctx, sqlDB, tpl.image); err != nil {
		return nil, err
	}
	afterRestore()
	return slices.Clone(tpl.names), nil
}

func isEmptyFile(ctx context.Context, sqlDB *sql.DB) (bool, error) {
	var file string
	if err := sqlDB.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file); err != nil {
		return false, err
	}
	if file == "" {
		return false, nil
	}
	var objects int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&objects); err != nil {
		return false, err
	}
	return objects == 0, nil
}

func readSettings(ctx context.Context, sqlDB *sql.DB) (fileSettings, error) {
	var s fileSettings
	for query, dest := range map[string]any{
		`PRAGMA user_version`:   &s.UserVersion,
		`PRAGMA application_id`: &s.ApplicationID,
		`PRAGMA page_size`:      &s.PageSize,
		`PRAGMA journal_mode`:   &s.JournalMode,
		`PRAGMA encoding`:       &s.Encoding,
	} {
		if err := sqlDB.QueryRowContext(ctx, query).Scan(dest); err != nil {
			return fileSettings{}, err
		}
	}
	return s, nil
}

func build(ctx context.Context) (*migrated, error) {
	dir, err := os.MkdirTemp("", "taskto-dbtest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, db.FileName)
	template, err := db.Open(ctx, file)
	if err != nil {
		return nil, err
	}
	baseline, err := readSettings(ctx, template)
	var applied []string
	if err == nil {
		applied, err = db.Migrate(ctx, template)
	}
	if err == nil {
		_, err = template.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	if closeErr := template.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := root.ReadFile(db.FileName)
	if err != nil {
		return nil, err
	}
	return &migrated{image: raw, names: applied, baseline: baseline}, nil
}

func restore(ctx context.Context, sqlDB *sql.DB, image []byte) error {
	dir, err := os.MkdirTemp("", "taskto-dbtest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	source := filepath.Join(dir, db.FileName)
	if err := os.WriteFile(source, image, 0o600); err != nil {
		return err
	}
	if err := renewInstallation(ctx, source); err != nil {
		return err
	}
	beforeBackup(source)
	sourcePath := filepath.ToSlash(source)
	if !strings.HasPrefix(sourcePath, "/") {
		sourcePath = "/" + sourcePath
	}
	sourceURI := url.URL{Scheme: "file", Path: sourcePath, RawQuery: "mode=ro"}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(driverConn any) error {
		for {
			inner, ok := driverConn.(unwrapper)
			if !ok {
				break
			}
			driverConn = inner.Unwrap()
		}
		r, ok := driverConn.(restorer)
		if !ok {
			return errors.New("dbtest: the driver cannot restore a database")
		}
		b, err := r.NewRestore(sourceURI.String())
		if err != nil {
			return err
		}
		if _, err := b.Step(-1); err != nil {
			return errors.Join(err, b.Finish())
		}
		return b.Finish()
	})
}

func renewInstallation(ctx context.Context, source string) error {
	copied, err := db.Open(ctx, source)
	if err != nil {
		return err
	}
	_, err = copied.ExecContext(ctx, `INSERT OR REPLACE INTO cli_installation (id, installation) VALUES (1, lower(hex(randomblob(16))))`)
	if closeErr := copied.Close(); err == nil {
		err = closeErr
	}
	return err
}
