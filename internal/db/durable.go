package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
)

const (
	pragmaFull   = "PRAGMA synchronous = FULL"
	pragmaNormal = "PRAGMA synchronous = NORMAL"
)

func Durable(ctx context.Context, sqlDB *sql.DB, write func(context.Context, *sql.Conn) error) error {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, pragmaFull); err != nil {
		return discard(conn, err)
	}
	werr := write(ctx, conn)
	if _, err := conn.ExecContext(context.WithoutCancel(ctx), pragmaNormal); err != nil {
		return discard(conn, fmt.Errorf("restore the connection's durability setting: %w", err))
	}
	if err := conn.Close(); err != nil {
		return err
	}
	return werr
}

func discard(conn *sql.Conn, cause error) error {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
	return cause
}
