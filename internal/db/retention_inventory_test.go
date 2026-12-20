package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const inventoryDoc = "../../docs/data-retention.md"

var (
	inventoryHeading = regexp.MustCompile("^### `([a-z]+)`")
	inventoryRow     = regexp.MustCompile("^\\| `([a-z0-9_]+)` \\| (.*) \\| (.*) \\|$")
	inventoryPath    = regexp.MustCompile("`((?:internal|cmd|docs|deploy)/[A-Za-z0-9_./-]+)`")
)

var cascadeRoots = map[string]string{
	"account":      "users",
	"conversation": "conversations",
	"space":        "spaces",
	"workspace":    "workspaces",
}

var ruleClasses = []string{"account", "conversation", "space", "workspace", "sweep", "manual", "derived", "kept"}

type inventoryEntry struct {
	table, class, deletion string
}

func readInventory(t *testing.T) []inventoryEntry {
	t.Helper()
	raw, err := os.ReadFile(inventoryDoc)
	if err != nil {
		t.Fatal(err)
	}
	var entries []inventoryEntry
	class := ""
	for line := range strings.SplitSeq(string(raw), "\n") {
		if m := inventoryHeading.FindStringSubmatch(line); m != nil {
			class = m[1]
			continue
		}
		if m := inventoryRow.FindStringSubmatch(line); m != nil {
			entries = append(entries, inventoryEntry{table: m[1], class: class, deletion: m[3]})
		}
	}
	return entries
}

func schemaTables(t *testing.T, d *sql.DB) []string {
	t.Helper()
	rows, err := d.Query(`SELECT name, coalesce(sql, '') FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names, virtual []string
	for rows.Next() {
		var name, ddl string
		if err := rows.Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
		if strings.HasPrefix(strings.ToUpper(ddl), "CREATE VIRTUAL TABLE") {
			virtual = append(virtual, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(names, func(name string) bool {
		return slices.ContainsFunc(virtual, func(v string) bool { return strings.HasPrefix(name, v+"_") })
	})
}

func cascadeParents(t *testing.T, d *sql.DB, tables []string) map[string][]string {
	t.Helper()
	parents := map[string][]string{}
	for _, table := range tables {
		rows, err := d.Query(`SELECT "table" FROM pragma_foreign_key_list(?) WHERE upper(on_delete) = 'CASCADE'`, table)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var parent string
			if err := rows.Scan(&parent); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			parents[table] = append(parents[table], parent)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	return parents
}

func reaches(parents map[string][]string, from, root string) bool {
	seen := map[string]bool{}
	queue := []string{from}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next == root {
			return true
		}
		if seen[next] {
			continue
		}
		seen[next] = true
		queue = append(queue, parents[next]...)
	}
	return false
}

func inventoryProblems(entries []inventoryEntry, tables []string, parents map[string][]string, fileExists func(string) bool) []string {
	var problems []string
	listed := map[string]bool{}
	for _, e := range entries {
		if listed[e.table] {
			problems = append(problems, fmt.Sprintf("%s is listed twice", e.table))
		}
		listed[e.table] = true
		if !slices.Contains(tables, e.table) {
			problems = append(problems, fmt.Sprintf("%s is listed but is not a table of the schema", e.table))
		}
		if !slices.Contains(ruleClasses, e.class) {
			problems = append(problems, fmt.Sprintf("%s is under %q, which is not a deletion class", e.table, e.class))
		}
		paths := inventoryPath.FindAllStringSubmatch(e.deletion, -1)
		if len(paths) == 0 {
			problems = append(problems, fmt.Sprintf("%s cites no file of its deletion path", e.table))
		}
		goFile := false
		for _, p := range paths {
			if !fileExists(p[1]) {
				problems = append(problems, fmt.Sprintf("%s cites %s, which does not exist", e.table, p[1]))
			}
			goFile = goFile || strings.HasSuffix(p[1], ".go")
		}
		if (e.class == "sweep" || e.class == "manual") && !goFile {
			problems = append(problems, fmt.Sprintf("%s is a %s rule and must cite the Go file that applies it", e.table, e.class))
		}
		if root, ok := cascadeRoots[e.class]; ok && !reaches(parents, e.table, root) {
			problems = append(problems, fmt.Sprintf("%s is classed %s but has no ON DELETE CASCADE path to %s", e.table, e.class, root))
		}
	}
	for _, table := range tables {
		if !listed[table] {
			problems = append(problems, fmt.Sprintf("%s has no row in docs/data-retention.md: say how its rows are deleted, or that they are kept", table))
		}
	}
	return problems
}

func migratedSchema(t *testing.T) (*sql.DB, []string) {
	t.Helper()
	d := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d, schemaTables(t, d)
}

func repoFileExists(path string) bool {
	_, err := os.Stat(filepath.Join("..", "..", path))
	return err == nil
}

func TestEveryTableHasADeletionRule(t *testing.T) {
	d, tables := migratedSchema(t)
	problems := inventoryProblems(readInventory(t), tables, cascadeParents(t, d, tables), repoFileExists)
	for _, p := range problems {
		t.Error(p)
	}
}

func TestTheInventoryFailsForATableWithNoRow(t *testing.T) {
	d, tables := migratedSchema(t)
	tables = append(tables, "a_table_added_without_a_row")
	problems := inventoryProblems(readInventory(t), tables, cascadeParents(t, d, tables), repoFileExists)
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "a_table_added_without_a_row has no row") {
		t.Fatalf("problems = %q", problems)
	}
}

func TestTheInventoryFailsForARowOfNoTable(t *testing.T) {
	d, tables := migratedSchema(t)
	entries := append(readInventory(t), inventoryEntry{table: "a_table_that_was_dropped", class: "kept", deletion: "`docs/data-retention.md`."})
	problems := inventoryProblems(entries, tables, cascadeParents(t, d, tables), repoFileExists)
	if len(problems) != 1 || !strings.Contains(problems[0], "a_table_that_was_dropped is listed but is not a table") {
		t.Fatalf("problems = %q", problems)
	}
}

func TestTheInventoryFailsForABrokenRow(t *testing.T) {
	d, tables := migratedSchema(t)
	parents := cascadeParents(t, d, tables)
	for name, entry := range map[string]inventoryEntry{
		"an unknown class":              {table: "users", class: "forgotten", deletion: "`internal/db/db.go`"},
		"a missing file":                {table: "users", class: "account", deletion: "`internal/db/no_such_file.go`"},
		"no file at all":                {table: "users", class: "account", deletion: "the purge"},
		"a sweep with no Go file":       {table: "sessions", class: "sweep", deletion: "`docs/data-retention.md`"},
		"a cascade that does not exist": {table: "schema_migrations", class: "account", deletion: "`internal/db/db.go`"},
	} {
		t.Run(name, func(t *testing.T) {
			others := slices.DeleteFunc(readInventory(t), func(e inventoryEntry) bool { return e.table == entry.table })
			problems := inventoryProblems(append(others, entry), tables, parents, repoFileExists)
			if len(problems) == 0 {
				t.Fatal("no problem found")
			}
		})
	}
}

func TestTheInventoryReadsEveryTableOnce(t *testing.T) {
	_, tables := migratedSchema(t)
	entries := readInventory(t)
	if len(entries) != len(tables) {
		t.Fatalf("%d rows for %d tables", len(entries), len(tables))
	}
}
