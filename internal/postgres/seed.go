package postgres

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/takiren/seqhunt/internal/engine"
	"github.com/takiren/seqhunt/internal/seed"
)

var (
	_ engine.SeedableEngine = Engine{}
	_ engine.Seeder         = (*database)(nil)
)

// SeededSettings is empty, because full tables need no tricks.
func (Engine) SeededSettings() map[string]string { return nil }

// Seed implements engine.Seeder.
//
// A table that cannot be filled only causes a warning.
func (d *database) Seed(ctx context.Context, opts seed.Options) (seed.Result, error) {
	var result seed.Result
	conn, err := d.connect(ctx)
	if err != nil {
		return result, err
	}
	defer closeConn(conn)

	// This also turns off foreign keys, so tables can refer to each other.
	if _, err := conn.Exec(ctx, "SET session_replication_role = replica"); err != nil {
		return result, err
	}
	c, err := loadCatalog(ctx, conn)
	if err != nil {
		return result, err
	}
	if err := c.chooseRows(ctx, conn, opts, &result); err != nil {
		return result, err
	}
	c.chooseValues(&result)

	tables := make([]*seed.Table, len(c.tables))
	for i, t := range c.tables {
		tables[i] = &t.Table
	}
	result.Warnings = append(result.Warnings, seed.Prepare(tables)...)

	for _, t := range c.tables {
		if t.Existing != nil {
			continue
		}
		if err := t.fill(ctx, conn, &result); err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s stays empty, so do not trust plans that read it: %v", t.Name, err))
		}
	}
	// VACUUM tells the planner that index-only scans need not visit the table.
	_, err = conn.Exec(ctx, "VACUUM (ANALYZE)")
	return result, err
}

// chooseRows sets how many rows each table gets. Tables that a migration has
// already filled keep their rows, because those are real.
func (c *catalog) chooseRows(ctx context.Context, conn *pgx.Conn, opts seed.Options, result *seed.Result) error {
	for _, t := range c.tables {
		t.Rows = opts.Rows
		wanted := false
		for _, name := range []string{t.name, t.schema + "." + t.name} {
			if n, ok := opts.Tables[name]; ok {
				t.Rows, wanted = n, true
				result.Tables = append(result.Tables, name)
			}
		}
		if wanted {
			if _, err := conn.Exec(ctx, "DELETE FROM "+t.only); err != nil {
				return err
			}
			continue
		}
		if len(t.columns) == 0 {
			continue
		}
		names := make([]string, len(t.columns))
		for i, col := range t.columns {
			names[i] = quote(col.name)
		}
		// The simple protocol returns the same text that COPY reads.
		results, err := conn.PgConn().Exec(ctx, "SELECT "+strings.Join(names, ", ")+" FROM "+t.only).ReadAll()
		if err != nil {
			return err
		}
		for _, row := range results[0].Rows {
			values := make([]*string, len(row))
			for i, v := range row {
				if v != nil {
					s := string(v)
					values[i] = &s
				}
			}
			t.Existing = append(t.Existing, values)
		}
	}
	return nil
}

// chooseValues sets the domain of each column.
func (c *catalog) chooseValues(result *seed.Result) {
	for _, t := range c.tables {
		if t.Existing != nil {
			continue
		}
		for i, col := range t.columns {
			if col.generated {
				continue
			}
			t.Columns[i].Domain = c.domain(col.typeID, col.modifier, hint{})
			if t.Columns[i].Domain == nil && !t.hasForeignKey(i) {
				filled := "NULL"
				if col.hasDefault {
					filled = "its default"
				}
				result.Warnings = append(result.Warnings, fmt.Sprintf(
					"%s.%s is always %s, because seqhunt cannot make values of type %s", t.Name, col.name, filled, c.types[col.typeID].name))
			}
		}
	}
}

func (t *table) hasForeignKey(column int) bool {
	return slices.ContainsFunc(t.ForeignKeys, func(fk *seed.ForeignKey) bool { return slices.Contains(fk.Columns, column) })
}

// fill loads the rows of a table.
//
// Which rows a partial index has is only known once they are loaded. So partial
// unique indexes are away during the load, and then their duplicates go.
func (t *table) fill(ctx context.Context, conn *pgx.Conn, result *seed.Result) error {
	for _, index := range t.partial {
		if _, err := conn.Exec(ctx, "DROP INDEX "+index.name); err != nil {
			return err
		}
	}
	failure := t.load(ctx, conn)
	for _, index := range t.partial {
		tag, err := conn.Exec(ctx, index.deleteDuplicates(t.sql))
		if err == nil {
			_, err = conn.Exec(ctx, index.definition)
		}
		if err != nil {
			return errors.Join(failure, fmt.Errorf("create %s again: %w", index.name, err))
		}
		if n := tag.RowsAffected(); n > 0 {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"%s has %d rows less, because they repeat a key of the partial index %s", t.Name, n, index.name))
		}
	}
	return failure
}

func (index partialIndex) deleteDuplicates(table string) string {
	condition := "(" + index.predicate + ")"
	if !index.nullsEqual {
		for _, k := range index.keys {
			condition += " AND (" + k + ") IS NOT NULL"
		}
	}
	return `DELETE FROM ` + table + ` t USING (
			SELECT tableoid AS tab, ctid AS pos, row_number() OVER (PARTITION BY ` + strings.Join(index.keys, ", ") + `) AS n
			FROM ` + table + ` WHERE ` + condition + `
		) d WHERE t.tableoid = d.tab AND t.ctid = d.pos AND d.n > 1`
}

func (t *table) load(ctx context.Context, conn *pgx.Conn) error {
	var columns []int
	var names []string
	for i, c := range t.columns {
		if !c.generated && (t.Columns[i].Domain != nil || t.hasForeignKey(i)) {
			columns = append(columns, i)
			names = append(names, quote(c.name))
		}
	}
	if t.Len() == 0 {
		return nil
	}
	if len(columns) == 0 {
		return errors.New("seqhunt cannot make values for any of its columns")
	}

	r, w := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.CloseWithError(t.write(w, columns))
	}()
	// COPY fills identity columns too, even GENERATED ALWAYS ones.
	_, err := conn.PgConn().CopyFrom(ctx, r, "COPY "+t.sql+" ("+strings.Join(names, ", ")+") FROM STDIN")
	_ = r.CloseWithError(errors.New("COPY has ended"))
	<-done
	return err
}

var copyEscaper = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

func (t *table) write(w io.Writer, columns []int) error {
	b := bufio.NewWriterSize(w, 1<<16)
	for n := range t.Len() {
		for i, c := range columns {
			if i > 0 {
				_ = b.WriteByte('\t')
			}
			value, ok := t.Value(c, n)
			if !ok {
				value = `\N`
			} else {
				value = copyEscaper.Replace(value)
			}
			_, _ = b.WriteString(value)
		}
		if err := b.WriteByte('\n'); err != nil { // errors stick to the writer
			return err
		}
	}
	return b.Flush()
}

// quote makes name an identifier.
func quote(name string) string { return pgx.Identifier{name}.Sanitize() }
