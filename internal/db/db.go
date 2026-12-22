package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"
)

const FileName = "taskto.db"

var pragmas = url.Values{
	"_busy_timeout": {"5000"},
	"_foreign_keys": {"1"},
	"_journal_mode": {"WAL"},
	"_synchronous":  {"NORMAL"},
	"_txlock":       {"immediate"},
}

func Open(ctx context.Context, path string) (*sql.DB, error) {
	return openWatched(ctx, path, defaultTxWatch(), countedWrap(nil))
}

func OpenWithBusyWait(ctx context.Context, path string, wait time.Duration) (*sql.DB, error) {
	d, err := dsn(path)
	if err != nil {
		return nil, err
	}
	d = strings.Replace(d, "_busy_timeout=5000", "_busy_timeout="+strconv.FormatInt(wait.Milliseconds(), 10), 1)
	return openDSN(ctx, path, d, defaultTxWatch(), countedWrap(nil))
}

func openWatched(ctx context.Context, path string, watch txWatch, wrap func(driver.Connector) driver.Connector) (*sql.DB, error) {
	dsn, err := dsn(path)
	if err != nil {
		return nil, err
	}
	return openDSN(ctx, path, dsn, watch, wrap)
}

func openDSN(ctx context.Context, path, dsn string, watch txWatch, wrap func(driver.Connector) driver.Connector) (*sql.DB, error) {
	inner, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	sqlDB := sql.OpenDB(timedConnector{Connector: wrap(inner), watch: watch})
	sqlDB.SetMaxIdleConns(idleConns())
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	return sqlDB, nil
}

const minIdleConns = 16

func idleConns() int { return max(minIdleConns, 2*runtime.GOMAXPROCS(0)) }

func dsn(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("database path %s: %w", path, err)
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	return u.String() + "?" + pragmas.Encode(), nil
}
