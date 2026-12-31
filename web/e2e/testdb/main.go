// Command testdb prepares an empty database for the web tests, before any
// server has generated keys or stored values sealed with them.
package main

import (
	"context"
	"log"
	"os"
	"path/filepath"

	"taskto.ai/taskto/internal/db"
)

func main() {
	ctx := context.Background()
	if len(os.Args) != 2 {
		log.Fatal("usage: testdb <empty directory>")
	}
	root, err := os.OpenRoot(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	defer root.Close()
	f, err := root.OpenFile(db.FileName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(os.Args[1], db.FileName))
	if err != nil {
		log.Fatal(err)
	}
	_, err = db.Migrate(ctx, conn)
	if closeErr := conn.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		log.Fatal(err)
	}
}
