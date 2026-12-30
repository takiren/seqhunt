package postgres

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/takiren/seqhunt/internal/seed"
)

// catalog is what seeding has to know about the schema.
type catalog struct {
	types  map[int64]dataType
	tables []*table
	checks []check
	today  time.Time
}

type table struct {
	seed.Table
	id      int64
	schema  string
	name    string
	sql     string        // the quoted name
	only    string        // the same without the tables that inherit from it
	numbers map[int16]int // from attnum to the position in Columns
	columns []column
	partial []partialIndex
}

type column struct {
	name       string
	typeID     int64
	modifier   int
	hasDefault bool
	generated  bool
	sources    []int16 // the columns that a generated column is made from
}

// partialIndex is a unique index with a WHERE clause.
type partialIndex struct {
	name       string // quoted
	definition string
	keys       []string
	predicate  string
	nullsEqual bool
}

// check is a CHECK constraint of a table or a domain.
type check struct {
	tableID    int64
	typeID     int64
	owner      string // "TABLE x" or "DOMAIN x"
	name       string
	definition string
}

// userObject leaves out what belongs to the system or to an extension.
const userObject = ` n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
	AND NOT EXISTS (SELECT 1 FROM pg_depend x WHERE x.objid = o.oid AND x.deptype = 'e') `

func loadCatalog(ctx context.Context, conn *pgx.Conn) (*catalog, error) {
	c := &catalog{types: map[int64]dataType{}, today: time.Now().UTC().Truncate(24 * time.Hour)}

	rows, err := conn.Query(ctx, `
		SELECT t.oid::int8, t.typname::text, t.typtype::text, t.typbasetype::int8, t.typtypmod, t.typnotnull,
		       t.typcategory::text, t.typelem::int8, coalesce(r.rngsubtype::int8, 0),
		       ARRAY(SELECT e.enumlabel::text FROM pg_enum e WHERE e.enumtypid = t.oid ORDER BY e.enumsortorder)
		FROM pg_type t LEFT JOIN pg_range r ON r.rngtypid = t.oid`)
	if err != nil {
		return nil, err
	}
	var id int64
	var t dataType
	_, err = pgx.ForEachRow(rows, []any{
		&id, &t.name, &t.kind, &t.base, &t.modifier, &t.notNull, &t.category, &t.element, &t.subtype, &t.labels,
	}, func() error {
		c.types[id] = t
		t.labels = nil // or the next row would share the array
		return nil
	})
	if err != nil {
		return nil, err
	}

	// A partitioned table routes the rows to its partitions.
	rows, err = conn.Query(ctx, `
		SELECT o.oid::int8, n.nspname::text, o.relname::text, o.relkind = 'p'
		FROM pg_class o JOIN pg_namespace n ON n.oid = o.relnamespace
		WHERE o.relkind IN ('r', 'p') AND NOT o.relispartition AND `+userObject+`
		ORDER BY n.nspname, o.relname`)
	if err != nil {
		return nil, err
	}
	byID := map[int64]*table{}
	var schema, name string
	var partitioned bool
	_, err = pgx.ForEachRow(rows, []any{&id, &schema, &name, &partitioned}, func() error {
		t := &table{id: id, schema: schema, name: name, sql: quote(schema) + "." + quote(name), numbers: map[int16]int{}}
		t.only = "ONLY " + t.sql
		if partitioned {
			t.only = t.sql // it has no rows of its own
		}
		t.Name = name
		if schema != "public" {
			t.Name = schema + "." + name
		}
		c.tables = append(c.tables, t)
		byID[id] = t
		return nil
	})
	if err != nil {
		return nil, err
	}

	rows, err = conn.Query(ctx, `
		SELECT attrelid::int8, attnum, attname::text, atttypid::int8, atttypmod, attnotnull, atthasdef, attgenerated <> '',
		       ARRAY(SELECT DISTINCT m[1]::int2 FROM pg_attrdef d, regexp_matches(d.adbin::text, ':varattno (\d+)', 'g') m
		             WHERE attgenerated <> '' AND d.adrelid = attrelid AND d.adnum = attnum)
		FROM pg_attribute WHERE attnum > 0 AND NOT attisdropped ORDER BY attrelid, attnum`)
	if err != nil {
		return nil, err
	}
	var number int16
	var notNull bool
	var col column
	_, err = pgx.ForEachRow(rows, []any{
		&id, &number, &col.name, &col.typeID, &col.modifier, &notNull, &col.hasDefault, &col.generated, &col.sources,
	}, func() error {
		if t := byID[id]; t != nil {
			t.numbers[number] = len(t.columns)
			t.columns = append(t.columns, col)
			t.Columns = append(t.Columns, seed.Column{Name: col.name, Nullable: !notNull && !c.notNull(col.typeID)})
		}
		col.sources = nil // or the next row would share the array
		return nil
	})
	if err != nil {
		return nil, err
	}

	// An index on an expression lists the columns in it only in its expression
	// tree. EXCLUDE constraints are kept by never repeating their columns.
	rows, err = conn.Query(ctx, `
		SELECT i.indrelid::int8, ARRAY(
			SELECT k FROM unnest(i.indkey::int2[]) WITH ORDINALITY AS u(k, position)
			WHERE k > 0 AND position <= i.indnkeyatts
			UNION
			SELECT m[1]::int2 FROM regexp_matches(i.indexprs::text, ':varattno (\d+)', 'g') m
			ORDER BY 1),
			i.indpred IS NOT NULL, i.indisexclusion, i.indnullsnotdistinct,
			i.indexrelid::regclass::text, pg_get_indexdef(i.indexrelid), coalesce(pg_get_expr(i.indpred, i.indrelid), ''),
			ARRAY(SELECT pg_get_indexdef(i.indexrelid, k, true) FROM generate_series(1, i.indnkeyatts) k)
		FROM pg_index i WHERE i.indisunique OR i.indisexclusion
		ORDER BY i.indisprimary DESC, i.indexrelid`)
	if err != nil {
		return nil, err
	}
	var from []int16
	var partial, exclusion bool
	var index partialIndex
	_, err = pgx.ForEachRow(rows, []any{
		&id, &from, &partial, &exclusion, &index.nullsEqual, &index.name, &index.definition, &index.predicate, &index.keys,
	}, func() error {
		if t := byID[id]; t != nil {
			key := t.positions(t.withoutGenerated(from))
			switch {
			case partial:
				t.SoftKeys = append(t.SoftKeys, key)
				if !exclusion {
					t.partial = append(t.partial, index)
				}
			case len(key) > 0:
				t.Keys = append(t.Keys, key)
			}
		}
		index.keys = nil
		return nil
	})
	if err != nil {
		return nil, err
	}

	rows, err = conn.Query(ctx, `
		SELECT conrelid::int8, confrelid::int8, conkey, confkey
		FROM pg_constraint WHERE contype = 'f' AND conparentid = 0 ORDER BY oid`)
	if err != nil {
		return nil, err
	}
	var parentID int64
	var to []int16
	_, err = pgx.ForEachRow(rows, []any{&id, &parentID, &from, &to}, func() error {
		if t, parent := byID[id], byID[parentID]; t != nil && parent != nil {
			t.ForeignKeys = append(t.ForeignKeys, &seed.ForeignKey{
				Columns: t.positions(from), Parent: &parent.Table, ParentColumns: parent.positions(to),
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	rows, err = conn.Query(ctx, `
		SELECT k.conrelid::int8, k.contypid::int8, k.conname::text, pg_get_constraintdef(k.oid),
		       CASE WHEN k.conrelid <> 0 THEN format('TABLE %I.%I', n.nspname, o.relname)
		            ELSE format('DOMAIN %I.%I', n.nspname, o.typname) END
		FROM pg_constraint k
		JOIN (SELECT oid, relname, NULL::name AS typname, relnamespace AS namespace FROM pg_class
		      UNION ALL SELECT oid, NULL, typname, typnamespace FROM pg_type) o
		  ON o.oid = CASE WHEN k.conrelid <> 0 THEN k.conrelid ELSE k.contypid END
		JOIN pg_namespace n ON n.oid = o.namespace
		WHERE k.contype = 'c' AND k.conislocal AND `+userObject+`
		ORDER BY k.oid`)
	if err != nil {
		return nil, err
	}
	var k check
	_, err = pgx.ForEachRow(rows, []any{&k.tableID, &k.typeID, &k.name, &k.definition, &k.owner}, func() error {
		c.checks = append(c.checks, k)
		return nil
	})
	return c, err
}

// notNull reports whether a type is a domain without NULL.
func (c *catalog) notNull(id int64) bool {
	t := c.types[id]
	return t.kind == "d" && (t.notNull || c.notNull(t.base))
}

// withoutGenerated replaces generated columns with those they are made from.
// If these never repeat, the generated ones hardly do either.
func (t *table) withoutGenerated(numbers []int16) []int16 {
	var all []int16
	for _, n := range numbers {
		if p, ok := t.numbers[n]; ok && t.columns[p].generated {
			all = append(all, t.columns[p].sources...)
		} else {
			all = append(all, n)
		}
	}
	slices.Sort(all)
	return slices.Compact(all)
}

func (t *table) positions(numbers []int16) []int {
	var positions []int
	for _, n := range numbers {
		if p, ok := t.numbers[n]; ok {
			positions = append(positions, p)
		}
	}
	return positions
}
