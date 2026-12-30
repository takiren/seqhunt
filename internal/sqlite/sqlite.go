// Package sqlite runs SQLite in this process and asks it for query plans.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"modernc.org/sqlite"

	"github.com/takiren/seqhunt/internal/engine"
	"github.com/takiren/seqhunt/internal/migration"
	"github.com/takiren/seqhunt/internal/plan"
)

// Engine is the SQLite engine.
type Engine struct{}

var _ engine.Engine = Engine{}

func (Engine) Name() string { return "sqlite" }

// DefaultImage is empty because SQLite is compiled into seqhunt.
func (Engine) DefaultImage() string { return "" }

// DefaultSettings turns off what would hide or add scans. With automatic_index,
// SQLite builds an index for one query by reading the whole table. With
// foreign_keys, a DELETE also shows how its child tables are checked, and a
// migration would decide that by leaving the pragma on or off.
func (Engine) DefaultSettings() map[string]string {
	return map[string]string{"automatic_index": "off", "foreign_keys": "off"}
}

type server struct {
	databases []*database
}

// Start implements engine.Engine. There is nothing to start.
func (Engine) Start(context.Context, string) (engine.Server, error) { return &server{}, nil }

// Close implements engine.Server.
func (s *server) Close() error {
	var errs []error
	for _, d := range s.databases {
		errs = append(errs, d.conn.Close(), d.db.Close())
	}
	return errors.Join(errs...)
}

// database is an in-memory database. It lives as long as its connection, so
// everything has to go through conn and never through db, which could silently
// open a second, empty database.
type database struct {
	db   *sql.DB
	conn *sql.Conn
}

// CreateDatabase implements engine.Server.
func (s *server) CreateDatabase(ctx context.Context, _ string) (engine.Database, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	d := &database{db: db, conn: conn}
	s.databases = append(s.databases, d)

	// A migration must not touch the files of the user.
	err = conn.Raw(func(c any) error {
		r, ok := c.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("the SQLite driver has no authorizer")
		}
		return r.RegisterAuthorizer(denyFiles)
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// authError is SQLITE_AUTH, the error for what denyFiles rejects.
const authError = 23

// denyFiles rejects ATTACH and VACUUM INTO, the statements that open files. It
// sees a plain VACUUM as an ATTACH without a name, and has to allow it.
func denyFiles(action sqlite.AuthorizerActionCode, file, _, _, _ string) sqlite.AuthorizerReturnCode {
	if action == sqlite.AuthAttach && file != "" {
		return sqlite.AuthorizerDeny
	}
	return sqlite.AuthorizerOK
}

// Apply implements migration.Applier. The driver lets SQLite itself split the
// script, so triggers and comments are safe.
func (d *database) Apply(ctx context.Context, script migration.Script) error {
	if _, err := d.conn.ExecContext(ctx, script.SQL); err != nil {
		if e, ok := errors.AsType[*sqlite.Error](err); ok && e.Code()&0xff == authError {
			return fmt.Errorf("ATTACH and VACUUM INTO are not allowed, to keep your files safe: %w", err)
		}
		return err
	}
	// A transaction left open would swallow the next scripts, and PRAGMA
	// foreign_keys does nothing inside one. BEGIN fails if there is one.
	if _, err := d.conn.ExecContext(ctx, "BEGIN; COMMIT"); err != nil {
		return fmt.Errorf("the script leaves a transaction open: %w", err)
	}
	return nil
}

type planner struct {
	conn   *sql.Conn
	schema schema
}

// NewPlanner implements engine.Database.
func (d *database) NewPlanner(ctx context.Context, settings map[string]string) (engine.Planner, error) {
	for name, value := range settings {
		if err := d.set(ctx, name, value); err != nil {
			return nil, fmt.Errorf("setting %s=%s: %w", name, value, err)
		}
	}
	if err := d.dropStatistics(ctx); err != nil {
		return nil, err
	}
	// EXPLAIN never writes. This makes sure of it.
	if _, err := d.conn.ExecContext(ctx, "PRAGMA query_only = on"); err != nil {
		return nil, err
	}
	s, err := loadSchema(ctx, d.conn)
	if err != nil {
		return nil, err
	}
	return &planner{conn: d.conn, schema: s}, nil
}

// Close does nothing: the connection belongs to the database.
func (p *planner) Close() {}

// pragmas are the settings that change plans. SQLite ignores unknown pragmas
// and reads bad values as off, and some pragmas have side effects, so accept
// only these.
var pragmas = map[string]bool{"automatic_index": true, "case_sensitive_like": true, "foreign_keys": true}

var switches = map[string]string{
	"on": "on", "true": "on", "yes": "on", "1": "on",
	"off": "off", "false": "off", "no": "off", "0": "off",
}

func (d *database) set(ctx context.Context, name, value string) error {
	if !pragmas[strings.ToLower(name)] {
		return fmt.Errorf("unsupported setting: want one of %s", strings.Join(slices.Sorted(maps.Keys(pragmas)), ", "))
	}
	v, ok := switches[strings.ToLower(value)]
	if !ok {
		return errors.New("want on or off")
	}
	// Pragmas cannot take parameters, but both parts are known words here.
	_, err := d.conn.ExecContext(ctx, "PRAGMA "+name+" = "+v)
	return err
}

// dropStatistics forgets what ANALYZE in a migration saw. The tables were
// almost empty then, which makes scans look cheap. Without statistics SQLite
// assumes large tables.
func (d *database) dropStatistics(ctx context.Context) error {
	tables, err := query(ctx, d.conn, "SELECT name FROM sqlite_schema WHERE name IN ('sqlite_stat1', 'sqlite_stat4')")
	if err != nil || len(tables) == 0 {
		return err
	}
	for _, t := range tables {
		if _, err := d.conn.ExecContext(ctx, "DELETE FROM "+text(t[0])); err != nil {
			return err
		}
	}
	// This analyzes nothing, but makes SQLite read the statistics again.
	_, err = d.conn.ExecContext(ctx, "ANALYZE sqlite_schema")
	return err
}

// Scans implements engine.Planner. The query is never executed.
func (p *planner) Scans(ctx context.Context, sql string) ([]plan.Scan, error) {
	args := arguments(sql)
	rows, err := query(ctx, p.conn, "EXPLAIN QUERY PLAN "+sql, args...)
	if err != nil {
		return nil, err
	}
	var lines []line
	for _, r := range rows {
		lines = append(lines, line{id: number(r[0]), parent: number(r[1]), detail: text(r[3])})
	}

	ops, err := explain(ctx, p.conn, sql, args...)
	if err != nil {
		return nil, err
	}
	return (&program{ops: ops, schema: p.schema}).scans(lines)
}

// explain returns the bytecode of a query, without that of its triggers.
func explain(ctx context.Context, conn *sql.Conn, sql string, args ...any) ([]op, error) {
	rows, err := query(ctx, conn, "EXPLAIN "+sql, args...)
	if err != nil {
		return nil, err
	}
	var ops []op
	for i, r := range rows {
		if number(r[0]) != i {
			break // the addresses of a trigger start from 0 again
		}
		ops = append(ops, op{code: text(r[1]), p1: number(r[2]), p2: number(r[3]), p3: number(r[4]), p4: text(r[5])})
	}
	return ops, nil
}

var (
	numbered = regexp.MustCompile(`\?(\d*)`)
	named    = regexp.MustCompile(`[:@$]([\p{L}\p{N}_$]+)`)
)

// arguments returns a NULL for every parameter in a query, because the driver
// rejects missing ones. It ignores extra ones, so this may find parameters in
// strings and comments too. A NULL tells the planner as little as no value.
func arguments(query string) []any {
	matches := numbered.FindAllStringSubmatch(query, -1)
	count := len(matches)
	for _, m := range matches {
		if n, err := strconv.Atoi(m[1]); err == nil && n <= 32766 { // the limit of SQLite
			count = max(count, n+len(matches))
		}
	}
	args := make([]any, count)
	seen := map[string]bool{}
	for _, m := range named.FindAllStringSubmatch(query, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			args = append(args, sql.Named(m[1], nil))
		}
	}
	return args
}

// query returns all rows at once, since there is only one connection.
func query(ctx context.Context, conn *sql.Conn, sql string, args ...any) (all [][]any, err error) {
	rows, err := conn.QueryContext(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		row := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range row {
			dest[i] = &row[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		all = append(all, row)
	}
	return all, rows.Err()
}

func number(v any) int {
	n, _ := v.(int64)
	return int(n)
}

func text(v any) string {
	s, _ := v.(string)
	return s
}
