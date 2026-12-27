package mysql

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

	"github.com/takiren/seqhunt/internal/plan"
)

type planner struct {
	database string
	db       *sql.DB
	conn     *sql.Conn
	recorder *recorder
	schema   *schema
}

// Close closes the connection.
func (p *planner) Close() {
	if p.conn != nil {
		_ = p.conn.Close()
	}
	_ = p.db.Close()
}

var settingName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (p *planner) prepare(ctx context.Context, settings map[string]string) error {
	// Do this before applying settings, which may affect it.
	var err error
	if p.schema, err = prepareSchema(ctx, p.conn, p.database); err != nil {
		return err
	}

	for _, name := range slices.Sorted(maps.Keys(settings)) {
		// A name cannot be a parameter.
		if !settingName.MatchString(name) {
			return fmt.Errorf("setting %q: not a valid name", name)
		}
		if _, err := p.conn.ExecContext(ctx, "SET SESSION "+name+" = ?", settingValue(settings[name])); err != nil {
			return fmt.Errorf("setting %s=%s: %w", name, settings[name], err)
		}
	}

	var modes string
	if err := p.conn.QueryRowContext(ctx, "SELECT @@SESSION.sql_mode").Scan(&modes); err != nil {
		return err
	}
	if _, err := p.conn.ExecContext(ctx, "SET SESSION sql_mode = ?", planningModes(modes)); err != nil {
		return err
	}
	// Version 1 is the only format in MySQL 8.0, which lacks the variable.
	versions, err := queryStrings(ctx, p.conn, "SHOW VARIABLES LIKE 'explain_json_format_version'")
	if err == nil && len(versions) > 0 {
		_, err = p.conn.ExecContext(ctx, "SET SESSION explain_json_format_version = 1")
	}
	return err
}

// planningModes drops the SQL modes that get in the way. MySQL no longer knows
// that the primary key determines the other columns of a row, so with
// ONLY_FULL_GROUP_BY it would reject "SELECT * ... GROUP BY id". ANSI_QUOTES
// changes how it prints queries, and sqlc does not know it either.
func planningModes(modes string) string {
	return strings.Join(slices.DeleteFunc(strings.Split(modes, ","), func(mode string) bool {
		return slices.Contains([]string{"ONLY_FULL_GROUP_BY", "ANSI_QUOTES", "ANSI"}, mode)
	}), ",")
}

// settingValue keeps numbers as numbers, because MySQL rejects '1' for them.
func settingValue(value string) any {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(value, 64); err == nil {
		return f
	}
	return value
}

// Scans plans query and returns how it reads each table. The query is never
// executed, so this is safe for INSERT, UPDATE and DELETE as well.
//
// MySQL evaluates a subquery like "id = (SELECT ...)" while planning, unless it
// depends on the rest of the query. On empty tables that gives NULL, which can
// make the condition disappear together with its tables. So plan such a
// subquery on its own, and the rest with a parameter in its place.
func (p *planner) Scans(ctx context.Context, query string) ([]plan.Scan, error) {
	var outer strings.Builder
	var found []plan.Scan
	end := 0
	for _, s := range comparedSubqueries(query) {
		scans, err := p.Scans(ctx, query[s.start:s.end])
		if err != nil {
			continue // most likely it does depend on the rest
		}
		found = append(found, scans...)
		outer.WriteString(query[end:s.start-1] + "?")
		end = s.end + 1
	}
	if end > 0 {
		outer.WriteString(query[end:])
		if scans, err := p.plan(ctx, outer.String()); err == nil {
			return append(scans, found...), nil
		}
	}
	return p.plan(ctx, query)
}

// plan tries values for the parameters until MySQL makes a plan.
func (p *planner) plan(ctx context.Context, query string) ([]plan.Scan, error) {
	types, err := p.parameterTypes(ctx, query)
	if err != nil {
		return nil, err
	}
	tries := candidates
	if len(types) == 0 {
		tries = tries[:1]
	}
	var first error
	try := func(change func(string) string) ([]plan.Scan, bool) {
		for _, v := range tries {
			filled, err := fill(query, types, v)
			if err == nil {
				var scans []plan.Scan
				if scans, err = p.explain(ctx, change(filled)); err == nil {
					return scans, true
				}
			}
			if first == nil {
				first = err
			}
		}
		return nil, false
	}
	if scans, ok := try(func(q string) string { return q }); ok {
		return scans, nil
	}
	if repeatDerivedTables(query) != query {
		if scans, ok := try(repeatDerivedTables); ok {
			return unique(scans), nil
		}
	}
	return nil, first
}

// unique drops the scans that repeatDerivedTables has doubled.
func unique(scans []plan.Scan) []plan.Scan {
	var kept []plan.Scan
	for _, s := range scans {
		if !slices.ContainsFunc(kept, func(k plan.Scan) bool {
			return k.Table == s.Table && k.Type == s.Type && slices.Equal(k.Indexes, s.Indexes) &&
				k.Condition == s.Condition && k.Filter == s.Filter
		}) {
			kept = append(kept, s)
		}
	}
	return kept
}

// parameterTypes prepares query, but does not execute it.
func (p *planner) parameterTypes(ctx context.Context, query string) ([]fieldType, error) {
	p.recorder.start()
	stmt, err := p.conn.PrepareContext(ctx, query)
	answer := p.recorder.stop()
	if err != nil {
		return nil, err
	}
	defer func() { _ = stmt.Close() }()
	return parameterTypes(answer)
}

func (p *planner) explain(ctx context.Context, query string) ([]plan.Scan, error) {
	var explained []byte
	if err := p.conn.QueryRowContext(ctx, "EXPLAIN FORMAT=JSON "+query).Scan(&explained); err != nil {
		return nil, err
	}
	// The plan has only aliases. The query that comes as a note has the tables.
	notes, err := queryStrings(ctx, p.conn, "SHOW WARNINGS")
	if err != nil {
		return nil, err
	}
	for _, row := range notes {
		if code := row[1]; code == "1003" {
			return p.schema.scans(explained, row[2], query)
		}
	}
	return nil, errors.New("EXPLAIN did not return the rewritten query")
}
