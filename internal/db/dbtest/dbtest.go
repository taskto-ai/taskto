package dbtest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"slices"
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

var (
	buildMu sync.Mutex
	image   []byte
	names   []string
)

func template(ctx context.Context) ([]byte, []string, error) {
	buildMu.Lock()
	defer buildMu.Unlock()
	if image == nil {
		built, applied, err := build(ctx)
		if err != nil {
			return nil, nil, err
		}
		image, names = built, applied
	}
	return image, slices.Clone(names), nil
}

func Migrate(ctx context.Context, sqlDB *sql.DB) ([]string, error) {
	fresh, err := isFresh(ctx, sqlDB)
	if err != nil || !fresh {
		return db.Migrate(ctx, sqlDB)
	}
	bytes, applied, err := template(ctx)
	if err != nil {
		return nil, err
	}
	if err := restore(ctx, sqlDB, bytes); err != nil {
		return nil, err
	}
	return applied, nil
}

func isFresh(ctx context.Context, sqlDB *sql.DB) (bool, error) {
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

func build(ctx context.Context) ([]byte, []string, error) {
	dir, err := os.MkdirTemp("", "taskto-dbtest-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, db.FileName)
	template, err := db.Open(ctx, file)
	if err != nil {
		return nil, nil, err
	}
	applied, err := db.Migrate(ctx, template)
	if err == nil {
		_, err = template.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	if closeErr := template.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	raw, err := root.ReadFile(db.FileName)
	return raw, applied, err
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
		b, err := r.NewRestore(source)
		if err != nil {
			return err
		}
		if _, err := b.Step(-1); err != nil {
			return errors.Join(err, b.Finish())
		}
		return b.Finish()
	})
}
