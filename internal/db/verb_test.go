package db

import "testing"

func TestAStatementIsKnownAsAReadOrAWrite(t *testing.T) {
	for query, want := range map[string]verb{
		`SELECT 1`:                              reads,
		"\n\t-- INSERT\n/* DELETE */ select 1":  reads,
		`SELECT ';INSERT INTO t', "a;b", [c;d]`: reads,
		`VALUES (1)`:                            reads,
		`EXPLAIN QUERY PLAN INSERT INTO t`:      reads,
		`PRAGMA synchronous = FULL`:             reads,
		`WITH a AS (SELECT 1) SELECT * FROM a`:  reads,
		`WITH a(x) AS (SELECT 1), b AS NOT MATERIALIZED (DELETE) SELECT 1`: reads,
		`VACUUM INTO ?`:                   reads,
		``:                                reads,
		`-- nothing`:                      reads,
		`insert INTO t VALUES (1)`:        writes,
		`UPDATE t SET v = 1 RETURNING id`: writes,
		`DELETE FROM t`:                   writes,
		`REPLACE INTO t VALUES (1)`:       writes,
		`CREATE TRIGGER x AFTER INSERT ON t BEGIN SELECT 1; END`: writes,
		`WITH a AS (SELECT 1) INSERT INTO t SELECT * FROM a`:     writes,
		`WITH RECURSIVE a(i) AS (SELECT 1) UPDATE t SET v = 1`:   writes,
		`VACUUM`:                                         writes,
		`SELECT 1; DELETE FROM t`:                        writes,
		`PRAGMA foreign_keys = 0; DROP TABLE t`:          writes,
		`SELECT 'it''s; x' ; ; INSERT INTO t VALUES (1)`: writes,
		`BEGIN IMMEDIATE`:                                begins,
		`savepoint s`:                                    begins,
		`COMMIT`:                                         reads,
		`COMMIT; DELETE FROM t`:                          writes,
		`DELETE FROM t; BEGIN; SELECT 1`:                 writes | begins,
		`VACUUM; BEGIN`:                                  writes | begins,
		`ROLLBACK TO s`:                                  reads,
		`WITH a AS (SELECT 1); SAVEPOINT s`:              writes | begins,
	} {
		if got := verbOf(query); got != want {
			t.Errorf("verbOf(%q) = %v, want %v", query, got, want)
		}
	}
}
