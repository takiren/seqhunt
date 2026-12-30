// Package seed makes up rows that respect the keys of a schema.
//
// Every value is computed from its table, column and row number. So a foreign
// key can point to a row by computing the key of that row, the order in which
// tables are filled does not matter, and every run makes the same rows.
package seed

import (
	"cmp"
	"hash/fnv"
	"slices"
)

// Options tells how many rows to make.
type Options struct {
	Rows int
	// Tables overrides Rows for single tables, by name.
	Tables map[string]int
}

// Result tells what happened to the tables.
type Result struct {
	// Tables holds the names in Options.Tables that exist.
	Tables []string
	// Warnings tell where the rows are not what the user would expect.
	Warnings []string
}

// Domain is an ordered set of values.
type Domain struct {
	Size uint64
	// Spread picks values from all over the domain, not just the first ones.
	Spread bool
	// Format returns the value at a position below Size. It must return a
	// different value for each.
	Format func(uint64) string
}

// Column is a column of a Table.
type Column struct {
	Name     string
	Nullable bool
	// Domain is nil if the database has to fill the column.
	Domain *Domain
}

// ForeignKey points from Columns to ParentColumns, both as positions.
type ForeignKey struct {
	Columns       []int
	Parent        *Table
	ParentColumns []int

	usable []int
}

// Table is a table to make rows for. Prepare has to be called before the rows
// are read.
type Table struct {
	Name        string
	Columns     []Column
	ForeignKeys []*ForeignKey
	// Rows is how many rows to make.
	Rows int
	// Existing holds the rows of a table that is not to be filled, with nil for
	// NULL. Foreign keys can point to them.
	Existing [][]*string

	seed    uint64
	columns []columnPlan
}

type columnPlan struct {
	foreignKeys []*ForeignKey // in order of preference
	null        bool          // in every row, because there is nothing to point to
}

const (
	// A value that need not be unique appears in about this many rows.
	rowsPerValue = 10
	minDistinct  = 100
	// One in nullEvery values is NULL where that is allowed.
	nullEvery = 10
	// maxDepth stops foreign keys that refer to each other in a circle.
	maxDepth = 1000
)

// Prepare has to know all tables before it decides how to make their rows.
func Prepare(tables []*Table) {
	for _, t := range tables {
		t.init()
	}
	for _, t := range tables {
		if t.Existing == nil {
			t.plan()
		}
	}
}

func (t *Table) init() {
	h := fnv.New64a()
	_, _ = h.Write([]byte(t.Name))
	t.seed = h.Sum64()
	t.columns = make([]columnPlan, len(t.Columns))
}

// plan decides which foreign key each column follows.
func (t *Table) plan() {
	// A column can belong to several foreign keys, like the tenant in
	// (tenant_id, user_id). The longest one decides, since its parent usually
	// satisfies the shorter ones too.
	byLength := slices.Clone(t.ForeignKeys)
	slices.SortStableFunc(byLength, func(a, b *ForeignKey) int { return cmp.Compare(len(b.Columns), len(a.Columns)) })
	for _, fk := range byLength {
		if len(fk.parents()) == 0 && fk.Parent.Existing != nil || fk.Parent.Len() == 0 {
			for _, c := range fk.Columns {
				t.columns[c].null = t.Columns[c].Nullable
			}
			continue
		}
		for _, c := range fk.Columns {
			t.columns[c].foreignKeys = append(t.columns[c].foreignKeys, fk)
		}
	}
}

// Len returns the number of rows.
func (t *Table) Len() int {
	if t.Existing != nil {
		return len(t.Existing)
	}
	return t.Rows
}

// Value returns a value of the n-th row. It is not ok if the value is NULL.
func (t *Table) Value(column, n int) (value string, ok bool) {
	return t.value(column, n, 0)
}

func (t *Table) value(column, row, depth int) (string, bool) {
	if t.Existing != nil {
		if v := t.Existing[row][column]; v != nil {
			return *v, true
		}
		return "", false
	}
	c, p := t.Columns[column], t.columns[column]
	if p.null {
		return "", false
	}
	if depth < maxDepth {
		for _, fk := range p.foreignKeys {
			parent, ok := t.parentRow(fk, row)
			if ok {
				return fk.Parent.value(fk.ParentColumns[slices.Index(fk.Columns, column)], parent, depth+1)
			}
			if c.Nullable {
				return "", false
			}
		}
	}
	if c.Domain == nil || c.Domain.Size == 0 {
		return "", false
	}

	size := c.Domain.Size
	random := t.random(column, row)
	if c.Nullable && random%nullEvery == 0 {
		return "", false
	}
	distinct := min(uint64(max(t.Rows/rowsPerValue, minDistinct)), size)
	position := random / nullEvery % distinct
	if c.Domain.Spread {
		position *= max(size/distinct, 1)
	}
	return c.Domain.Format(position % size), true
}

// parentRow returns the row that fk points to. It is not ok if fk is NULL.
func (t *Table) parentRow(fk *ForeignKey, row int) (int, bool) {
	random := t.random(len(t.Columns)+slices.Index(t.ForeignKeys, fk), row)
	if t.canBeNull(fk) && random%nullEvery == 0 {
		return 0, false
	}
	random /= nullEvery
	if fk.Parent == t {
		// Only point to earlier rows, which makes a tree.
		if row == 0 {
			return 0, !t.canBeNull(fk) && !t.sharesColumn(fk)
		}
		return int(random % uint64(row)), true
	}
	if parents := fk.parents(); parents != nil {
		return parents[random%uint64(len(parents))], true
	}
	return int(random % uint64(fk.Parent.Len())), true
}

// parents returns the existing rows that fk can point to, which are those
// without NULL. It returns nil if the parent has no existing rows.
func (fk *ForeignKey) parents() []int {
	if fk.usable == nil {
		for row, values := range fk.Parent.Existing {
			if !slices.ContainsFunc(fk.ParentColumns, func(c int) bool { return values[c] == nil }) {
				fk.usable = append(fk.usable, row)
			}
		}
	}
	return fk.usable
}

func (t *Table) canBeNull(fk *ForeignKey) bool {
	return slices.ContainsFunc(fk.Columns, func(c int) bool {
		return t.Columns[c].Nullable
	})
}

// sharesColumn reports whether fk refers to the very columns it consists of,
// so that a row pointing to itself would never get a value.
func (t *Table) sharesColumn(fk *ForeignKey) bool {
	for _, c := range fk.Columns {
		if slices.Contains(fk.ParentColumns, c) {
			return true
		}
	}
	return false
}

func (t *Table) random(stream, row int) uint64 {
	return Mix(t.seed + Mix(uint64(stream)<<40+uint64(row)))
}

// Mix scrambles x. Different inputs have different outputs.
func Mix(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return x ^ x>>31
}
