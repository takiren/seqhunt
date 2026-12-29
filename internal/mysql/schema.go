package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"
)

// padding is the name of the column that prepareSchema adds.
const padding = "seqhunt_padding"

// schema is what reading a plan needs to know about the database.
type schema struct {
	database string
	// columns holds the columns of every table, but not of views.
	columns map[string]map[string]bool
	// viewTables are the tables that the definitions of views read.
	viewTables []tableRef
}

// prepareSchema changes the empty tables so that MySQL plans as if they were
// full. It keeps the names and the leading columns of all indexes.
//
// MySQL looks up a row by its whole primary or unique key while it is still
// planning. Finding none, it stops and leaves every table out of the plan. So
// each such key gets one more column at its end: the lookup may then find many
// rows, and MySQL plans it like any other.
//
// MySQL also likes to scan small tables. So the statistics are overwritten to
// claim many rows, and indexes that find a single one of them.
func prepareSchema(ctx context.Context, conn *sql.Conn, database string) (*schema, error) {
	s := &schema{database: database, columns: map[string]map[string]bool{}}

	columns, err := queryStrings(ctx, conn, `
		SELECT c.TABLE_NAME, c.COLUMN_NAME, t.ENGINE
		FROM information_schema.COLUMNS c JOIN information_schema.TABLES t USING (TABLE_SCHEMA, TABLE_NAME)
		WHERE c.TABLE_SCHEMA = DATABASE() AND t.TABLE_TYPE = 'BASE TABLE'
		ORDER BY c.TABLE_NAME, c.ORDINAL_POSITION`)
	if err != nil {
		return nil, err
	}
	engines := map[string]string{}
	var tables []string
	for _, row := range columns {
		table, column := row[0], row[1]
		if s.columns[table] == nil {
			s.columns[table] = map[string]bool{}
			tables = append(tables, table)
		}
		s.columns[table][column] = true
		engines[table] = row[2]
	}

	views, err := queryStrings(ctx, conn, "SELECT TABLE_NAME FROM information_schema.VIEWS WHERE TABLE_SCHEMA = DATABASE()")
	if err != nil {
		return nil, err
	}
	for _, row := range views {
		// Old versions leave the definition in information_schema empty.
		definition, err := queryStrings(ctx, conn, "SHOW CREATE VIEW "+quote(row[0]))
		if err != nil {
			return nil, err
		}
		s.viewTables = append(s.viewTables, s.tablesIn(definition[0][1])...)
	}

	// Foreign keys do not affect plans, but would forbid changing the keys they
	// refer to. Their indexes stay.
	foreignKeys, err := queryStrings(ctx, conn, `
		SELECT TABLE_NAME, CONSTRAINT_NAME FROM information_schema.TABLE_CONSTRAINTS
		WHERE TABLE_SCHEMA = DATABASE() AND CONSTRAINT_TYPE = 'FOREIGN KEY'`)
	if err != nil {
		return nil, err
	}
	for _, row := range foreignKeys {
		if _, err := conn.ExecContext(ctx, "ALTER TABLE "+quote(row[0])+" DROP FOREIGN KEY "+quote(row[1])); err != nil {
			return nil, err
		}
	}

	for _, table := range tables {
		if s.columns[table][padding] {
			continue // prepared by an earlier planner
		}
		if err := prepareTable(ctx, conn, table, engines[table]); err != nil {
			return nil, fmt.Errorf("prepare table %s: %w", table, err)
		}
	}

	const rows, pages = 1_000_000, 20_000
	for _, stmt := range []string{
		fmt.Sprintf(`UPDATE mysql.innodb_table_stats
			SET n_rows = %d, clustered_index_size = %d, sum_of_other_index_sizes = %d
			WHERE database_name = DATABASE()`, rows, pages, pages),
		fmt.Sprintf(`UPDATE mysql.innodb_index_stats
			SET stat_value = IF(stat_name LIKE 'n_diff%%', %d, %d)
			WHERE database_name = DATABASE()`, rows, pages),
		"FLUSH TABLES", // or MySQL keeps using what it has read before
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("fake statistics: %w", err)
		}
	}
	return s, nil
}

func prepareTable(ctx context.Context, conn *sql.Conn, table, engine string) error {
	var name, ddl string
	if err := conn.QueryRowContext(ctx, "SHOW CREATE TABLE "+quote(table)).Scan(&name, &ddl); err != nil {
		return err
	}
	alter := "ALTER TABLE " + quote(table) + " "
	// The column is invisible, so "INSERT INTO t VALUES (...)" still works.
	change := alter + "ADD COLUMN " + padding + " TINYINT NOT NULL DEFAULT 0 INVISIBLE, STATS_PERSISTENT = 1, STATS_AUTO_RECALC = 0"
	if engine != "InnoDB" {
		change += ", ENGINE = InnoDB" // others know that they are empty
	}
	if _, err := conn.ExecContext(ctx, change); err != nil {
		return err
	}
	for _, key := range uniqueKeys(ddl) {
		_, err := conn.ExecContext(ctx, alter+key.padded)
		// Some keys are too long for one more column. The next best thing is an
		// index that is not unique. A primary key has to stay as it is, and
		// queries that look it up fail with an error.
		var failure *mysql.MySQLError
		if errors.As(err, &failure) && (failure.Number == errTooManyKeyParts || failure.Number == errKeyTooLong) {
			err = nil
			if key.notUnique != "" {
				_, err = conn.ExecContext(ctx, alter+key.notUnique)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

const (
	errTooManyKeyParts = 1070
	errKeyTooLong      = 1071
)

// uniqueKey holds the ALTER TABLE clauses that replace a unique key.
type uniqueKey struct{ padded, notUnique string }

// uniqueKeys finds the primary and unique keys in the output of
// SHOW CREATE TABLE, which has every key on its own line.
func uniqueKeys(ddl string) []uniqueKey {
	var keys []uniqueKey
	for line := range strings.Lines(ddl) {
		def := strings.TrimSuffix(strings.TrimSpace(line), ",")
		if strings.HasPrefix(def, "PRIMARY KEY ") {
			keys = append(keys, uniqueKey{padded: "DROP PRIMARY KEY, ADD " + padKey(def)})
		} else if rest, ok := strings.CutPrefix(def, "UNIQUE KEY "); ok {
			drop := "DROP INDEX " + tokenize(rest)[0].text + ", ADD "
			keys = append(keys, uniqueKey{padded: drop + padKey(def), notUnique: drop + "KEY " + rest})
		}
	}
	return keys
}

// padKey adds the padding column to the end of a key definition.
func padKey(def string) string {
	depth := 0
	for _, t := range tokenize(def) {
		switch t.text {
		case "(":
			depth++
		case ")":
			if depth--; depth == 0 {
				return def[:t.pos] + "," + padding + def[t.pos:]
			}
		}
	}
	return def
}

// queryStrings returns the rows of query, with NULL as "".
func queryStrings(ctx context.Context, conn *sql.Conn, query string) ([][]string, error) {
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var all [][]string
	for rows.Next() {
		values := make([]sql.NullString, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		row := make([]string, len(columns))
		for i, v := range values {
			row[i] = v.String
		}
		all = append(all, row)
	}
	return all, rows.Err()
}
