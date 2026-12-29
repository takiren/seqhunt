package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/takiren/seqhunt/internal/engine"
	"github.com/takiren/seqhunt/internal/migration"
	"github.com/takiren/seqhunt/internal/plan"
)

const testSchema = `
CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE, name TEXT, age INTEGER);
CREATE INDEX users_name_idx ON users (name);
CREATE INDEX users_lower_idx ON users (lower(name));
CREATE TABLE users_copy (id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE, name TEXT, age INTEGER);
CREATE TABLE orders (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users (id),
    status TEXT NOT NULL,
    note TEXT,
    shipped_at TEXT
);
CREATE INDEX orders_user_idx ON orders (user_id, status);
CREATE INDEX orders_unshipped_idx ON orders (id) WHERE shipped_at IS NULL;
CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT) WITHOUT ROWID;
CREATE TABLE "odd USING ""name" (id INTEGER PRIMARY KEY, a INTEGER);
CREATE INDEX "odd (index" ON "odd USING ""name" (a);
CREATE VIEW noted AS SELECT * FROM orders WHERE note IS NOT NULL;
CREATE TRIGGER noted_update INSTEAD OF UPDATE ON noted BEGIN
    UPDATE orders SET note = new.note WHERE id = old.id;
END;
CREATE VIRTUAL TABLE docs USING fts5(title, body);
CREATE VIRTUAL TABLE "my ""boxes" USING rtree(id, x0, x1);
CREATE VIRTUAL TABLE terms USING fts5vocab(docs, row);
CREATE TABLE audit (id INTEGER PRIMARY KEY, message TEXT);
CREATE TRIGGER kv_audit AFTER DELETE ON kv BEGIN
    DELETE FROM audit WHERE message = old.k;
    INSERT INTO audit (message) VALUES ('deleted; ' || old.k);
END;
`

func newDatabase(t *testing.T, scripts ...string) engine.Database {
	t.Helper()
	server, err := Engine{}.Start(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	})
	db, err := server.CreateDatabase(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range scripts {
		if err := db.Apply(t.Context(), migration.Script{SQL: s}); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func newPlanner(t *testing.T, db engine.Database, settings map[string]string) engine.Planner {
	t.Helper()
	p, err := db.NewPlanner(t.Context(), settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

var short = map[plan.ScanType]string{plan.SeqScan: "seq", plan.FullIndexScan: "full", plan.IndexScan: "index"}

type queryTest struct {
	query string
	want  string // "table:type" for each scan
}

func testQueries(t *testing.T, p engine.Planner, tests []queryTest) {
	t.Helper()
	for _, tt := range tests {
		found, err := p.Scans(t.Context(), tt.query)
		if err != nil {
			t.Errorf("%s: %v", tt.query, err)
			continue
		}
		var got []string
		for _, s := range found {
			got = append(got, s.Table+":"+short[s.Type])
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s:\n got %v\nwant %v\n%+v", tt.query, got, tt.want, found)
		}
	}
}

func TestScans(t *testing.T) {
	p := newPlanner(t, newDatabase(t, testSchema), Engine{}.DefaultSettings())
	testQueries(t, p, []queryTest{
		// Filters.
		{"SELECT * FROM users WHERE id = ?", "users:index"},
		{"SELECT * FROM users WHERE id > ?1 AND id < ?2", "users:index"},
		{"SELECT * FROM users WHERE email = :email", "users:index"},
		{"SELECT * FROM users WHERE lower(name) = lower(@name)", "users:index"},
		{"SELECT * FROM users WHERE name IN (/*SLICE:names*/?)", "users:index"},
		{"SELECT * FROM users WHERE age = $age", "users:seq"},
		{"SELECT * FROM orders WHERE user_id = ? AND status > ?", "orders:index"},
		{"SELECT * FROM orders WHERE status = ?", "orders:seq"},
		{"SELECT user_id FROM orders WHERE status = ?", "orders:full"},
		{"SELECT id FROM orders WHERE shipped_at IS NULL", "orders:index"},
		{"SELECT * FROM kv WHERE k = ?", "kv:index"},
		{"SELECT * FROM kv WHERE k IN (?, ?)", "kv:index"},
		{"SELECT * FROM kv WHERE v = ?", "kv:seq"},
		// The value is unknown, so SQLite cannot turn this into a range.
		{"SELECT * FROM users WHERE name LIKE ?", "users:seq"},

		// The rowid gives the order. Only reading a page of it is fine.
		{"SELECT * FROM users ORDER BY id LIMIT ?", "users:full"},
		{"SELECT * FROM users ORDER BY id DESC LIMIT ? OFFSET ?", "users:full"},
		{"SELECT * FROM kv ORDER BY k LIMIT ?", "kv:full"},
		{"SELECT * FROM users ORDER BY id", "users:seq"},
		{"SELECT * FROM users WHERE age = ? ORDER BY id LIMIT ?", "users:seq"},
		{"SELECT * FROM users WHERE age = ? OR ? IS NULL ORDER BY id LIMIT ?", "users:seq"},
		{"SELECT * FROM users WHERE name IS NOT NULL AND age IS NOT NULL ORDER BY id LIMIT 5", "users:seq"},
		{"SELECT * FROM users ORDER BY age LIMIT ?", "users:seq"},
		{"SELECT * FROM users WHERE age NOT IN (SELECT a FROM \"odd USING \"\"name\") ORDER BY id LIMIT 1", `users:seq odd USING "name:index`},
		{"SELECT o.* FROM orders o JOIN users u ON u.id = o.user_id ORDER BY o.id LIMIT ?", "orders:full users:index"},
		{"SELECT o.* FROM orders o JOIN users u ON u.id = o.user_id WHERE u.age = ? ORDER BY o.id LIMIT ?", "orders:seq users:index"},
		{"SELECT * FROM users u LEFT JOIN orders o ON o.user_id = u.id ORDER BY u.id LIMIT ?", "users:full orders:index"},
		{"SELECT u.* FROM users u LEFT JOIN orders o ON o.user_id = u.id WHERE o.id IS NULL ORDER BY u.id LIMIT ?", "users:seq orders:index"},
		{"SELECT o.* FROM orders o LEFT JOIN users u ON u.id = o.user_id WHERE u.age IS NULL ORDER BY o.id LIMIT ?", "orders:seq users:index"},

		// SQLite turns this EXISTS into the same join as above.
		{"SELECT * FROM orders o WHERE EXISTS (SELECT 1 FROM users u WHERE u.id = o.user_id) LIMIT ?", "orders:full users:index"},

		// Aggregates.
		{"SELECT min(id) FROM users WHERE EXISTS (SELECT 1 FROM audit WHERE audit.id = users.age)", "users:seq audit:index"},
		{"SELECT count(*) FROM kv", "kv:seq"},
		{"SELECT count(*) FROM audit", "audit:seq"},
		{"SELECT min(id) FROM users", "users:index"},
		{"SELECT max(name) FROM users", "users:index"},
		{"SELECT min(name) FROM users", "users:index"},
		{"SELECT max(age) FROM users", "users:seq"},
		{"SELECT max(id) FROM users WHERE age = ?", "users:seq"},
		{"SELECT max(n) FROM (SELECT age AS n FROM users LIMIT 5)", "users:full"},

		// OR.
		{"SELECT * FROM users u WHERE email = ? OR id = ?", "users:index"},
		{"SELECT * FROM users WHERE email = ? OR id IN (SELECT user_id FROM orders WHERE note = ?)", "users:index orders:seq"},
		{"SELECT * FROM users WHERE email = ? OR name = ? OR (id = ? AND age = ?)", "users:index"},
		{"SELECT * FROM users WHERE email = ? OR age = ?", "users:seq"},

		// Joins without an index must not hide behind an automatic one.
		{"SELECT * FROM audit a JOIN audit b ON b.message = a.message", "audit:seq audit:seq"},
		{"SELECT * FROM users u FULL JOIN audit a ON a.message = u.name", "users:seq audit:seq audit:seq"},

		// One alias for different tables, and names that need quotes.
		{"SELECT * FROM users x WHERE id IN (SELECT user_id FROM orders x WHERE x.note = ?)", "users:index orders:seq"},
		{"SELECT (SELECT count(*) FROM audit x WHERE x.message = ?), (SELECT v FROM kv x WHERE x.k = ?)", "audit:seq kv:index"},
		{`SELECT * FROM "odd USING ""name" WHERE a = ?`, `odd USING "name:index`},
		{`SELECT * FROM "odd USING ""name" AS "a USING INDEX b" WHERE id = ?`, `odd USING "name:index`},
		{`SELECT * FROM audit AS "CONSTANT ROW"`, "audit:seq"},
		{"SELECT name FROM sqlite_schema WHERE type = ?", "sqlite_schema:seq"},

		// Subqueries, views and CTEs are not tables, but they contain some.
		{"SELECT 1", ""},
		{"VALUES (1), (2)", ""},
		{"SELECT * FROM noted WHERE id = ?", "orders:index"},
		{"SELECT * FROM noted", "orders:seq"},
		{"WITH a AS MATERIALIZED (SELECT * FROM audit) SELECT * FROM a x JOIN a y", "audit:seq"},
		{"SELECT * FROM users WHERE age IN (SELECT user_id FROM orders)", "users:seq orders:index"},
		{"SELECT * FROM orders WHERE note IN (SELECT id FROM users)", "orders:seq users:index"},
		{"SELECT * FROM users u WHERE EXISTS (SELECT 1 FROM orders o WHERE o.user_id = u.id)", "users:seq orders:index"},
		{"SELECT id FROM users WHERE id = ? UNION SELECT id FROM audit ORDER BY 1", "users:index audit:seq"},
		{"SELECT id FROM users WHERE id = ? UNION ALL SELECT id FROM audit WHERE id = ?", "users:index audit:index"},
		{"SELECT id FROM users WHERE id = ? EXCEPT SELECT id FROM audit", "users:index audit:seq"},
		{`WITH RECURSIVE tree (n) AS (
			SELECT id FROM users WHERE id = ?
			UNION ALL
			SELECT o.id FROM orders o JOIN tree ON o.user_id = tree.n
		) SELECT * FROM tree`, "users:index orders:index"},
		{"WITH RECURSIVE c (n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c WHERE n < ?) SELECT * FROM c", ""},
		{"SELECT id, row_number() OVER (ORDER BY age) FROM users", "users:seq"},

		{"SELECT * FROM audit WHERE message IN (SELECT k FROM kv)", "audit:seq kv:index"},
		// SQLite walks all users here instead of making a list of their ids.
		{"SELECT * FROM orders WHERE user_id IN (SELECT id FROM users)", "orders:index users:seq"},
		{"SELECT * FROM orders WHERE (user_id, status) IN (SELECT id, name FROM users WHERE age = ?)", "orders:index users:seq"},
		{"SELECT * FROM users u WHERE (email = ? OR id = ?) AND age IN (SELECT id FROM audit WHERE message = ?)", "users:index audit:seq"},
		{"SELECT * FROM kv x JOIN kv y ON y.k = x.v WHERE x.k = ? OR x.k > ?", "kv:index kv:index"},
		{"SELECT user_id, sum(id) OVER (PARTITION BY status) FROM orders WHERE user_id = ?", "orders:index"},
		{"SELECT status, count(*) FROM orders WHERE user_id = ? GROUP BY status HAVING count(*) > ? ORDER BY 2", "orders:index"},
		{"SELECT * FROM users u JOIN orders o ON o.user_id = u.id JOIN audit a ON a.message = o.note WHERE u.email = ?", "users:index orders:index audit:seq"},

		// Virtual tables.
		{"SELECT * FROM docs WHERE docs MATCH ? ORDER BY rank", "docs:index"},
		{"SELECT * FROM docs AS d WHERE d.title MATCH ?", "docs:index"},
		{"SELECT * FROM docs WHERE rowid = ?", "docs:index"},
		{"SELECT * FROM docs WHERE title = ?", "docs:seq"},
		{`SELECT * FROM "my ""boxes" WHERE x0 > ?`, `my "boxes:index`},
		{`SELECT * FROM "my ""boxes" WHERE id = ?`, `my "boxes:index`},
		{`SELECT * FROM "my ""boxes"`, `my "boxes:seq`},
		{"SELECT * FROM users u, json_each(u.name) j WHERE u.id = ?", "users:index"},

		// Writes. The trigger on kv scans audit, but it is not in the query.
		{"INSERT INTO orders (user_id, status) VALUES (?, ?) RETURNING id", ""},
		{"INSERT INTO orders (user_id, status) VALUES (?, ?), (?, ?)", ""},
		{"INSERT INTO kv (k, v) VALUES (?, ?) ON CONFLICT (k) DO UPDATE SET v = excluded.v", ""},
		{"INSERT INTO audit (message) SELECT name FROM users WHERE age = ?", "users:seq"},
		{"INSERT INTO users_copy SELECT * FROM users", "users:seq"},
		{"REPLACE INTO kv (k, v) VALUES (?, ?)", ""},
		{"UPDATE users SET name = ? WHERE id = ? RETURNING *", "users:index"},
		{"UPDATE users SET name = ? WHERE age = ?", "users:seq"},
		{"UPDATE users SET age = o.id FROM orders o WHERE o.user_id = users.id AND users.id = ?", "users:index orders:index"},
		{"DELETE FROM kv WHERE k = ?", "kv:index"},
		{"DELETE FROM audit WHERE message = ?", "audit:seq"},
		{"DELETE FROM audit", "audit:seq"},
		{"DELETE FROM audit WHERE id IN (SELECT id FROM orders WHERE note = ?)", "audit:index orders:seq"},
		{"UPDATE users SET id = id + 1 WHERE id > ?", "users:index"},
		{"UPDATE kv SET k = ? WHERE k = ? OR v = ?", "kv:seq"},
		{"UPDATE noted SET note = ? WHERE id = ?", "orders:index"},
		{"INSERT INTO kv (k, v) SELECT name, email FROM users WHERE id = ? ON CONFLICT (k) DO UPDATE SET v = (SELECT max(message) FROM audit)", "users:index audit:seq"},
		{"DELETE FROM kv", "kv:seq"},
	})
}

// A LIMIT does not help a filter without an index: if nothing matches, SQLite
// reads the whole table.
func TestFilterWithLimitIsNeverAPage(t *testing.T) {
	p := newPlanner(t, newDatabase(t, testSchema, "CREATE TABLE plain (id INTEGER PRIMARY KEY, age INTEGER, name TEXT); CREATE TABLE other (id INTEGER PRIMARY KEY, body TEXT)"), Engine{}.DefaultSettings())
	for _, filter := range []string{
		"age = ?", "age <> ?", "age IS ?", "age IS NOT ?", "age IS NULL", "age NOT NULL", "age", "NOT age",
		"age BETWEEN ? AND ?", "age NOT BETWEEN ? AND ?", "age IN (?, ?)", "age IN (?, ?, ?, ?)", "age NOT IN (?, ?, ?)",
		"name LIKE ?", "name NOT LIKE ?", "name GLOB ?", "(? IS NULL OR age = ?)", "age = ? OR name LIKE ?",
		"NOT (age = ? AND name LIKE ?)", "CASE WHEN age > ? THEN 1 ELSE 0 END", "coalesce(age, ?) = ?",
		"(age, name) IS (?, ?)", "(age, name) > (?, ?)", "(age, name) IN (SELECT id, body FROM other)",
		"(age, name) NOT IN (SELECT id, body FROM other)", "age IN (SELECT id FROM other)",
		"age NOT IN (SELECT id FROM other)", "name IN (SELECT body FROM other)", "name NOT IN (SELECT body FROM other)",
		"EXISTS (SELECT 1 FROM other WHERE body = plain.name)", "NOT EXISTS (SELECT 1 FROM other WHERE body = plain.name)",
		"EXISTS (SELECT 1 FROM orders WHERE user_id = plain.id)", "NOT EXISTS (SELECT 1 FROM orders WHERE user_id = plain.id)",
		"EXISTS (SELECT 1 FROM kv WHERE k = plain.name)", "NOT EXISTS (SELECT 1 FROM kv WHERE k = plain.name)",
		"NOT EXISTS (SELECT 1 FROM other WHERE id = plain.age)",
		"age = (SELECT max(id) FROM other)", "age > (SELECT count(*) FROM orders WHERE user_id = plain.id)",
		"age IS TRUE", "age IS NOT FALSE", "typeof(age) = 'text'", "age IS DISTINCT FROM ?",
	} {
		for _, format := range []string{
			"SELECT * FROM plain WHERE %s LIMIT ?",
			"SELECT * FROM plain WHERE %s ORDER BY plain.id LIMIT ? OFFSET ?",
			"SELECT min(id) FROM plain WHERE %s",
			"SELECT EXISTS (SELECT 1 FROM plain WHERE %s)",
			"SELECT DISTINCT name FROM plain WHERE %s LIMIT ?",
			"SELECT * FROM plain LEFT JOIN other a ON a.id = plain.id WHERE %s ORDER BY plain.id LIMIT ?",
		} {
			query := strings.Replace(format, "%s", filter, 1)
			found, err := p.Scans(t.Context(), query)
			if err != nil {
				t.Errorf("%s: %v", query, err)
				continue
			}
			if !slices.ContainsFunc(found, func(s plan.Scan) bool { return s.Table == "plain" && s.Type == plan.SeqScan }) {
				t.Errorf("%s: got %+v, want a seq_scan of plain", query, found)
			}
		}
	}
}

func TestScanDetails(t *testing.T) {
	p := newPlanner(t, newDatabase(t, testSchema), Engine{}.DefaultSettings())
	for query, want := range map[string]plan.Scan{
		"SELECT * FROM orders o WHERE user_id = ? AND status > ?": {
			Table: "orders", Type: plan.IndexScan,
			Indexes: []string{"orders_user_idx"}, Condition: "(user_id=? AND status>?)",
		},
		"SELECT * FROM users WHERE id = ? OR email = ?": {
			Table: "users", Type: plan.IndexScan,
			Indexes: []string{"INTEGER PRIMARY KEY", "sqlite_autoindex_users_1"}, Condition: "(rowid=?) OR (email=?)",
		},
		"SELECT * FROM audit a LEFT JOIN kv ON kv.k = a.message WHERE a.id = ?": {
			Table: "audit", Type: plan.IndexScan, Indexes: []string{"INTEGER PRIMARY KEY"}, Condition: "(rowid=?)",
		},
		`SELECT id FROM "odd USING ""name" WHERE a = ?`: {
			Table: `odd USING "name`, Type: plan.IndexScan, Indexes: []string{"odd (index"}, Condition: "(a=?)",
		},
		"SELECT * FROM kv ORDER BY k LIMIT 1": {Table: "kv", Type: plan.FullIndexScan, Indexes: []string{"PRIMARY KEY"}},
	} {
		found, err := p.Scans(t.Context(), query)
		if err != nil || len(found) == 0 {
			t.Errorf("%s: %v, %v", query, found, err)
			continue
		}
		got := found[0]
		if got.Table != want.Table || got.Type != want.Type || !slices.Equal(got.Indexes, want.Indexes) || got.Condition != want.Condition {
			t.Errorf("%s:\n got %+v\nwant %+v", query, got, want)
		}
	}
}

func TestScansErrors(t *testing.T) {
	p := newPlanner(t, newDatabase(t, testSchema), nil)
	for query, want := range map[string]string{
		"SELECT * FROM missing":                 "no such table",
		"SELECT unknown_function(id) FROM kv":   "no such column",
		"SELECT * FROM terms WHERE term = ?":    "fts5vocab",
		"SELECT * FROM users WHERE":             "incomplete input",
		"SELECT nope(1) FROM users WHERE id=?1": "no such function",
	} {
		if found, err := p.Scans(t.Context(), query); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, %v, want an error with %q", query, found, err, want)
		}
	}
	// A plan that this package does not know must not pass as "no scan".
	prog := &program{ops: []op{{code: "Init"}, {code: "Rewind"}}}
	for _, detail := range []string{"SCAN t", "SEARCH t USING INDEX i (a=?)", "WALK t", "SEARCH t"} {
		if found, err := prog.scans([]line{{id: 1, detail: detail}}); err == nil {
			t.Errorf("%s: got %v, want an error", detail, found)
		}
	}
}

func TestSettings(t *testing.T) {
	db := newDatabase(t, testSchema, "CREATE TABLE plain (id INTEGER PRIMARY KEY, message TEXT)")
	for name, value := range map[string]string{
		"no_such_pragma": "on", "writable_schema": "on", "foreign_keys; DROP TABLE users": "on",
		"foreign_keys": "maybe", "automatic_index": "on; DROP TABLE users",
	} {
		if _, err := db.NewPlanner(t.Context(), map[string]string{name: value}); err == nil {
			t.Errorf("accepted %s=%s", name, value)
		}
	}

	// An automatic index is built by a scan, whatever the setting.
	p := newPlanner(t, db, map[string]string{"automatic_index": "ON", "case_sensitive_like": "1", "foreign_keys": "true"})
	testQueries(t, p, []queryTest{
		{"SELECT * FROM audit a JOIN plain b ON b.message = a.message", "audit:seq plain:seq"},
		{"SELECT * FROM users WHERE name LIKE 'a%'", "users:index"},
		// Deleting a parent looks for children, and inserting one does not.
		{"DELETE FROM users WHERE id = ?", "users:index orders:index"},
		{"INSERT INTO users (id, email) SELECT id, message FROM audit WHERE id = ?", "audit:index"},
	})
}

func TestForeignKeysOfMigrationsAreIgnored(t *testing.T) {
	db := newDatabase(t,
		"CREATE TABLE a (id INTEGER PRIMARY KEY); CREATE TABLE b (a_id INTEGER REFERENCES a (id));",
		"PRAGMA foreign_keys = ON;")
	p := newPlanner(t, db, Engine{}.DefaultSettings())
	testQueries(t, p, []queryTest{{"DELETE FROM a WHERE id = ?", "a:index"}})
}

func TestStatisticsOfMigrationsAreIgnored(t *testing.T) {
	db := newDatabase(t, testSchema, "INSERT INTO users (email, name) VALUES ('a', 'a'), ('b', 'a'); ANALYZE;")
	p := newPlanner(t, db, Engine{}.DefaultSettings())
	testQueries(t, p, []queryTest{{"SELECT * FROM users WHERE name = ?", "users:index"}})
}

func TestApply(t *testing.T) {
	db := newDatabase(t,
		"", "  \n", "-- only a comment\n", "/* another */",
		"BEGIN; CREATE TABLE a (id INTEGER PRIMARY KEY, x TEXT DEFAULT ';'); COMMIT;",
		"PRAGMA foreign_keys = OFF;",
		"PRAGMA journal_mode = WAL; VACUUM;",
		`CREATE TRIGGER a_insert AFTER INSERT ON a WHEN new.x IS NULL BEGIN
			UPDATE a SET x = CASE WHEN new.id > 1 THEN 'x;' ELSE 'y' END WHERE id = new.id; -- END;
			SELECT 1;
		END;
		INSERT INTO a (x) VALUES (NULL);`,
		"CREATE TEMP TABLE scratch (x TEXT)",
		"DROP TABLE a; CREATE TABLE a (id INTEGER PRIMARY KEY, y TEXT); CREATE INDEX a_y ON a (y)",
	)
	p := newPlanner(t, db, nil)
	testQueries(t, p, []queryTest{
		{"SELECT * FROM a WHERE y = ?", "a:index"},
		{"SELECT * FROM scratch", "scratch:seq"},
	})
}

func TestApplyErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "out.db")
	for script, want := range map[string]string{
		"CREATE TABLE a (id INTEGER); CREATE TABLE a (id INTEGER)": "already exists",
		"BEGIN; CREATE TABLE a (id INTEGER)":                       "leaves a transaction open",
		"ATTACH '" + file + "' AS other":                           "not allowed",
		"VACUUM INTO '" + file + "'":                               "not allowed",
	} {
		err := newDatabase(t).Apply(t.Context(), migration.Script{SQL: script})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error with %q", script, err, want)
		}
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("a migration wrote a file: %v", err)
	}
}

func TestDatabasesAreSeparate(t *testing.T) {
	server, err := Engine{}.Start(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		db, err := server.CreateDatabase(t.Context(), "same")
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Apply(t.Context(), migration.Script{SQL: "CREATE TABLE a (id INTEGER)"}); err != nil {
			t.Error(err)
		}
	}
	if err := server.Close(); err != nil {
		t.Error(err)
	}
}

func TestCanceledContext(t *testing.T) {
	db := newDatabase(t, testSchema)
	p := newPlanner(t, db, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Scans(ctx, "SELECT 1"); err == nil {
		t.Error("want an error")
	}
	// The database must still be there, not a new empty one.
	testQueries(t, p, []queryTest{{"SELECT * FROM users", "users:seq"}})
}
