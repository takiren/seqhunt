// Package seed makes up rows that respect the keys of a schema.
//
// Every value is computed from its table, column and row number. So a foreign
// key can point to a row by computing the key of that row, the order in which
// tables are filled does not matter, and every run makes the same rows.
package seed

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"math/bits"
	"slices"
	"strings"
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

	enum *enumeration
}

// Table is a table to make rows for. Prepare has to be called before the rows
// are read.
type Table struct {
	Name        string
	Columns     []Column
	Keys        [][]int // the positions of the columns of each unique key
	ForeignKeys []*ForeignKey
	// Rows is how many rows to make. The keys may allow only fewer.
	Rows int
	// Existing holds the rows of a table that is not to be filled, with nil for
	// NULL. Foreign keys can point to them.
	Existing [][]*string

	seed    uint64
	planned int   // how many rows are computed
	kept    []int // the computed rows without duplicates, or nil for all
	columns []columnPlan
}

type columnPlan struct {
	foreignKeys []*ForeignKey // in order of preference
	inKey       bool
	serial      bool // a different value in every row
	enum        *enumeration
}

// enumeration walks all combinations of several domains without repeating one.
// Each domain is a digit of a counter that advances in big steps.
type enumeration struct {
	product, step uint64
	div, size     uint64
}

func (e *enumeration) digit(row int) uint64 {
	hi, lo := bits.Mul64(uint64(row)%e.product, e.step)
	_, counter := bits.Div64(hi, lo, e.product)
	return counter / e.div % e.size
}

const (
	// maxProduct keeps the counter of an enumeration from overflowing.
	maxProduct = 1 << 40
	// A value that need not be unique appears in about this many rows.
	rowsPerValue = 10
	minDistinct  = 100
	// One in nullEvery values is NULL where that is allowed.
	nullEvery = 10
	// maxDepth stops foreign keys that refer to each other in a circle.
	maxDepth = 1000
)

// Prepare decides how to make the rows of all tables, parents first. It
// returns warnings about tables that cannot have as many rows as wanted.
func Prepare(tables []*Table) []string {
	for _, t := range tables {
		t.init()
	}
	var warnings []string
	visited := map[*Table]bool{}
	var visit func(*Table)
	visit = func(t *Table) {
		if visited[t] {
			return
		}
		visited[t] = true
		for _, fk := range t.ForeignKeys {
			visit(fk.Parent)
		}
		if t.Existing != nil {
			return
		}
		t.plan()
		if n := t.Len(); n < t.Rows {
			warnings = append(warnings, fmt.Sprintf(
				"%s gets %d rows instead of %d, because its unique keys allow no more", t.Name, n, t.Rows))
		}
	}
	for _, t := range tables {
		visit(t)
	}
	return warnings
}

func (t *Table) init() {
	h := fnv.New64a()
	_, _ = h.Write([]byte(t.Name))
	t.seed = h.Sum64()
	t.planned = t.Rows
	t.columns = make([]columnPlan, len(t.Columns))
	for _, key := range t.Keys {
		for _, c := range key {
			t.columns[c].inKey = true
		}
	}
}

// plan gives every key a part that makes it unique.
func (t *Table) plan() {
	// A column can belong to several foreign keys, like the tenant in
	// (tenant_id, user_id). The longest one decides, since its parent usually
	// satisfies the shorter ones too.
	byLength := slices.Clone(t.ForeignKeys)
	slices.SortStableFunc(byLength, func(a, b *ForeignKey) int { return cmp.Compare(len(b.Columns), len(a.Columns)) })
	for _, fk := range byLength {
		if fk.Parent.Len() == 0 {
			continue // nothing to point to
		}
		for _, c := range fk.Columns {
			t.columns[c].foreignKeys = append(t.columns[c].foreignKeys, fk)
		}
	}

	for _, key := range t.Keys {
		if parts, _ := t.parts(key); len(parts) > 0 {
			if size := product(parts); size < uint64(t.planned) {
				t.planned = int(size)
			}
		}
	}
	var unproven [][]int
	for _, key := range t.Keys {
		if parts, exact := t.parts(key); len(parts) > 0 && !t.makeUnique(parts, exact) {
			unproven = append(unproven, key)
		}
	}
	if len(unproven) > 0 {
		t.dropDuplicates(unproven)
	}
}

// makeUnique reports whether the parts of a key now never repeat together.
func (t *Table) makeUnique(parts []part, exact bool) bool {
	var free []part
	var widest *part
	for _, p := range parts {
		if p.foreignKey != nil {
			if p.foreignKey.enum == nil {
				free = append(free, p)
			}
			continue
		}
		if t.columns[p.column].serial {
			return true
		}
		if t.columns[p.column].enum == nil {
			free = append(free, p)
			if widest == nil || p.size >= widest.size {
				widest = &p
			}
		}
	}
	if widest != nil && widest.size >= uint64(t.planned) {
		t.columns[widest.column].serial = true
		return true
	}

	// No column is wide enough on its own, so combine them.
	total := product(free)
	step := total*5/8 | 1
	for gcd(step, total) != 1 {
		step += 2
	}
	div := uint64(1)
	for _, p := range free {
		if div >= total {
			break // the rest of the digits would always be 0
		}
		e := &enumeration{product: total, step: step, div: div, size: p.size}
		if p.foreignKey != nil {
			p.foreignKey.enum = e
		} else {
			t.columns[p.column].enum = e
		}
		div *= p.size
	}
	return exact && len(free) > 0 && total >= uint64(t.planned)
}

func gcd(a, b uint64) uint64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// product returns how many combinations parts have, but at most maxProduct.
func product(parts []part) uint64 {
	total := uint64(1)
	for _, p := range parts {
		hi, lo := bits.Mul64(total, p.size)
		if hi > 0 || lo > maxProduct {
			return maxProduct
		}
		total = lo
	}
	return total
}

func (t *Table) dropDuplicates(keys [][]int) {
	seen := make([]map[string]bool, len(keys))
	for i := range seen {
		seen[i] = map[string]bool{}
	}
	kept := make([]int, 0, t.planned)
	values := make([]string, len(keys))
rows:
	for row := range t.planned {
		for i, key := range keys {
			var b strings.Builder
			for _, c := range key {
				v, ok := t.value(c, row, 0)
				fmt.Fprintf(&b, "%t%d:%s", ok, len(v), v)
			}
			values[i] = b.String()
			if seen[i][values[i]] {
				continue rows
			}
		}
		for i, v := range values {
			seen[i][v] = true
		}
		kept = append(kept, row)
	}
	t.kept = kept
}

// Len returns the number of rows.
func (t *Table) Len() int {
	switch {
	case t.Existing != nil:
		return len(t.Existing)
	case t.kept != nil:
		return len(t.kept)
	}
	return t.planned
}

// Value returns a value of the n-th row. It is not ok if the value is NULL.
func (t *Table) Value(column, n int) (value string, ok bool) {
	return t.value(column, t.row(n), 0)
}

// row returns the number that the values of the n-th row are computed from.
func (t *Table) row(n int) int {
	if n < len(t.kept) {
		return t.kept[n]
	}
	return n
}

func (t *Table) value(column, row, depth int) (string, bool) {
	if t.Existing != nil {
		if v := t.Existing[row][column]; v != nil {
			return *v, true
		}
		return "", false
	}
	c, p := t.Columns[column], t.columns[column]
	if depth < maxDepth {
		for _, fk := range p.foreignKeys {
			parent, ok := t.parentRow(fk, row)
			if ok {
				return fk.Parent.value(fk.ParentColumns[slices.Index(fk.Columns, column)], parent, depth+1)
			}
			if c.Nullable && !p.inKey {
				return "", false
			}
		}
	}
	if c.Domain == nil || c.Domain.Size == 0 {
		return "", false
	}

	size := c.Domain.Size
	random := t.random(column, row)
	position, distinct := uint64(0), uint64(0)
	switch {
	case p.serial:
		position, distinct = uint64(row), uint64(max(t.planned, 1))
	case p.enum != nil:
		position, distinct = p.enum.digit(row), size
	case c.Nullable && !p.inKey && random%nullEvery == 0:
		return "", false
	default:
		distinct = uint64(max(t.planned/rowsPerValue, minDistinct))
		distinct = min(distinct, size)
		position = random / nullEvery % distinct
	}
	if c.Domain.Spread {
		position *= max(size/distinct, 1)
	}
	return c.Domain.Format(position % size), true
}

// parentRow returns the row that fk points to. It is not ok if fk is NULL.
func (t *Table) parentRow(fk *ForeignKey, row int) (int, bool) {
	if fk.enum != nil {
		return fk.Parent.row(int(fk.enum.digit(row))), true
	}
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
	return fk.Parent.row(int(random % uint64(fk.Parent.Len()))), true
}

func (t *Table) canBeNull(fk *ForeignKey) bool {
	return slices.ContainsFunc(fk.Columns, func(c int) bool {
		return t.Columns[c].Nullable && !t.columns[c].inKey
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

// part is what varies on its own within a key: a foreign key or a column.
type part struct {
	size       uint64
	column     int // -1 for a foreign key
	foreignKey *ForeignKey
}

// parts splits a key. It is not exact if the key has only some columns of a
// foreign key, which may repeat where the whole foreign key does not.
func (t *Table) parts(key []int) (parts []part, exact bool) {
	exact = true
	seen := map[*ForeignKey]bool{}
	for _, c := range key {
		if fks := t.columns[c].foreignKeys; len(fks) > 0 {
			fk := fks[0]
			if seen[fk] {
				continue
			}
			seen[fk] = true
			for _, other := range fk.Columns {
				if !slices.Contains(key, other) {
					exact = false
				}
			}
			parts = append(parts, part{size: uint64(fk.Parent.Len()), column: -1, foreignKey: fk})
		} else if d := t.Columns[c].Domain; d != nil {
			parts = append(parts, part{size: d.Size, column: c})
		}
	}
	return parts, exact
}
