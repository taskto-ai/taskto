//go:build !dbguard

package db

import "database/sql/driver"

func guarded(c driver.Connector) driver.Connector { return c }
