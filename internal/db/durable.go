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
	restored := false
	defer func() {
		if !restored {
			_ = discard(conn)
		}
	}()
	if _, err := conn.ExecContext(ctx, pragmaFull); err != nil {
		return err
	}
	werr := write(ctx, conn)
	if _, err := conn.ExecContext(context.WithoutCancel(ctx), pragmaNormal); err != nil {
		return fmt.Errorf("restore the connection's durability setting: %w", err)
	}
	restored = true
	if err := conn.Close(); err != nil {
		return err
	}
	return werr
}

func discard(conn *sql.Conn) error {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	return conn.Close()
}
