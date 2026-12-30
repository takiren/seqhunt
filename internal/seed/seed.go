// Package seed makes up rows that respect the keys of a schema.
//
// Every value is computed from its table, column and row number. So a foreign
// key can point to a row by computing the key of that row, the order in which
// tables are filled does not matter, and every run makes the same rows.
package seed

import (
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

	// fixed holds the indexes into Columns of those that something else
	// decides. Only parents that match them can be picked.
	fixed   []int
	decides bool             // whether any column is left to decide
	enum    *enumeration     // picks the parents, if not nil
	usable  []int            // the existing parents without NULL
	matches map[string][]int // the parents by the values of the fixed columns
}

// Table is a table to make rows for. Prepare has to be called before the rows
// are read.
type Table struct {
	Name    string
	Columns []Column
	Keys    [][]int // the positions of the columns of each unique key
	// SoftKeys are unique if that costs no rows.
	SoftKeys    [][]int
	ForeignKeys []*ForeignKey
	// Rows is how many rows to make. The keys may allow only fewer.
	Rows int
	// Existing holds the rows of a table that is not to be filled, with nil for
	// NULL. Foreign keys can point to them.
	Existing [][]*string

	seed     uint64
	planned  bool
	computed int   // how many rows are computed
	kept     []int // the computed rows without duplicates, or nil for all
	columns  []columnPlan
}

type columnPlan struct {
	foreignKey *ForeignKey // decides the value, if not nil
	referenced bool        // by a foreign key
	// pinned columns are never NULL by chance, and depend only on tables that
	// were planned earlier. So looking up a key always comes to an end.
	pinned bool
	null   bool // in every row
	serial bool // a different value in every row
	enum   *enumeration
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
	// goldenRatio spreads the steps of an enumeration evenly. With a simple
	// fraction, the last digit would only ever have a few values.
	goldenRatio = 0.6180339887498949
	// A value that need not be unique appears in about this many rows.
	rowsPerValue = 10
	minDistinct  = 100
	// One in nullEvery values is NULL where that is allowed.
	nullEvery = 10
	// maxAttempts is how many rows are computed for each one that is wanted, if
	// some may be duplicates.
	maxAttempts = 8
)

// Prepare decides how to make the rows of all tables. It returns warnings about
// tables that cannot have as many rows as wanted, or that have rows that point
// to nothing.
func Prepare(tables []*Table) []string {
	for _, t := range tables {
		t.init()
	}
	for _, t := range tables {
		for _, fk := range t.ForeignKeys {
			for _, c := range fk.ParentColumns {
				fk.Parent.columns[c].referenced = true
				fk.Parent.columns[c].pinned = true
			}
		}
	}
	for _, t := range tables {
		t.pin()
	}
	for waiting := slices.Clone(tables); len(waiting) > 0; {
		next := 0
		for i, t := range waiting {
			if t.conflict() < waiting[next].conflict() {
				next = i
			}
		}
		waiting[next].plan()
		waiting = slices.Delete(waiting, next, next+1)
	}

	var warnings []string
	for _, t := range tables {
		if n := t.Len(); t.Existing == nil && n < t.Rows {
			warnings = append(warnings, fmt.Sprintf(
				"%s gets %d rows instead of %d, because there are not enough unique values for its keys", t.Name, n, t.Rows))
		}
		for _, fk := range t.ForeignKeys {
			if n := t.missing(fk); n > 0 {
				warnings = append(warnings, fmt.Sprintf("%d rows of %s point to missing rows of %s", n, t.Name, fk.Parent.Name))
			}
		}
	}
	return warnings
}

func (t *Table) init() {
	h := fnv.New64a()
	_, _ = h.Write([]byte(t.Name))
	t.seed = h.Sum64()
	t.computed = t.Rows
	t.planned = t.Existing != nil
	t.columns = make([]columnPlan, len(t.Columns))
	for _, fk := range t.ForeignKeys {
		fk.usable = nil
		for row, values := range fk.Parent.Existing {
			if !slices.ContainsFunc(fk.ParentColumns, func(c int) bool { return values[c] == nil }) {
				fk.usable = append(fk.usable, row)
			}
		}
	}
}

// pin makes one column different in every row for each key that has one with
// enough values. It pins all columns of the other keys.
func (t *Table) pin() {
	wide := func(key []int) bool {
		best := -1
		for _, c := range key {
			if t.columns[c].serial {
				return true
			}
			d := t.Columns[c].Domain
			if d == nil || d.Size < uint64(t.Rows) || t.inForeignKey(c) {
				continue
			}
			if best < 0 || d.Size >= t.Columns[best].Domain.Size {
				best = c
			}
		}
		if best < 0 {
			return false
		}
		t.columns[best].serial = true
		t.columns[best].pinned = true
		return true
	}
	for _, key := range t.Keys {
		if !wide(key) {
			for _, c := range key {
				t.columns[c].pinned = true
			}
		}
	}
	for _, key := range t.SoftKeys {
		wide(key)
	}
}

func (t *Table) inForeignKey(column int) bool {
	return slices.ContainsFunc(t.ForeignKeys, func(fk *ForeignKey) bool { return slices.Contains(fk.Columns, column) })
}

// conflict tells how bad it is to plan t now, while the parents of some pinned
// columns are not planned yet. It only matters if tables refer to each other in
// a circle.
func (t *Table) conflict() int {
	worst := 0
	for _, fk := range t.ForeignKeys {
		if fk.Parent.planned || fk.Parent == t {
			continue
		}
		for _, c := range fk.Columns {
			switch {
			case !t.columns[c].pinned:
			case slices.ContainsFunc(t.ForeignKeys, func(other *ForeignKey) bool {
				return other.Parent.planned && other.count() > 0 && slices.Contains(other.Columns, c)
			}):
				worst = max(worst, 1) // another foreign key can decide it
			case t.canBeNull(c):
				worst = max(worst, 2)
			default:
				worst = max(worst, 3)
			}
		}
	}
	return worst
}

// canBeNull reports whether a column can be NULL in every row.
func (t *Table) canBeNull(column int) bool {
	p := t.columns[column]
	return t.Columns[column].Nullable && !p.referenced && !p.serial
}

func (t *Table) plan() {
	if t.Existing != nil {
		return
	}
	t.assignForeignKeys()

	var unproven [][]int
	limit := t.Rows
	for _, key := range t.Keys {
		if t.isUnique(key) {
			continue
		}
		unproven = append(unproven, key)
		if parts, _ := t.parts(key); len(parts) > 0 {
			if size := product(parts); size < uint64(limit) {
				limit = int(size)
			}
		}
	}
	t.computed = limit
	attempts := uint64(limit) * maxAttempts
	unproven = slices.DeleteFunc(unproven, func(key []int) bool {
		size, ok := t.makeUnique(key)
		if ok {
			attempts = min(attempts, size)
		}
		return ok
	})
	if len(unproven) > 0 {
		for i, p := range t.columns {
			if p.serial {
				attempts = min(attempts, t.Columns[i].Domain.Size)
			}
		}
		t.computed = int(attempts)
		t.dropDuplicates(unproven, limit)
	}
	t.planned = true
}

// assignForeignKeys decides which foreign key each column follows. A column can
// belong to several, like the tenant in (tenant_id, user_id). The longest one
// comes first, since its parent usually satisfies the shorter ones too.
func (t *Table) assignForeignKeys() {
	order := slices.Clone(t.ForeignKeys)
	slices.SortStableFunc(order, func(a, b *ForeignKey) int {
		if a.Parent.planned != b.Parent.planned {
			if a.Parent.planned {
				return -1
			}
			return 1
		}
		return len(b.Columns) - len(a.Columns)
	})
	decided := make([]bool, len(t.Columns))
	for _, fk := range order {
		empty := fk.Parent.planned && fk.count() == 0 || !fk.canCompute()
		for i, c := range fk.Columns {
			p := &t.columns[c]
			if !decided[c] && (empty || !fk.Parent.planned && p.pinned) {
				// There is no parent to take the value from.
				if t.canBeNull(c) {
					p.null = true
				}
				decided[c] = p.null || p.pinned
				fk.fixed = append(fk.fixed, i)
				continue
			}
			if decided[c] {
				fk.fixed = append(fk.fixed, i)
				continue
			}
			decided[c] = true
			p.foreignKey = fk
			fk.decides = true
		}
	}
}

// canCompute reports whether the columns that fk refers to have known values.
func (fk *ForeignKey) canCompute() bool {
	if fk.Parent.Existing != nil {
		return true
	}
	return !slices.ContainsFunc(fk.ParentColumns, func(c int) bool {
		return fk.Parent.Columns[c].Domain == nil && !fk.Parent.inForeignKey(c)
	})
}

// isUnique reports whether a key never repeats, however its other columns are
// chosen. NULL is different from NULL.
func (t *Table) isUnique(key []int) bool {
	return slices.ContainsFunc(key, func(c int) bool {
		p := t.columns[c]
		return p.serial || p.null || p.foreignKey == nil && t.Columns[c].Domain == nil && t.Columns[c].Nullable
	})
}

// part is what varies on its own within a key: a foreign key or a column.
type part struct {
	size       uint64
	column     int // -1 for a foreign key
	foreignKey *ForeignKey
}

// parts splits a key. It is not exact if different combinations of the parts
// can have the same values, as when the key has only some columns of a foreign
// key.
func (t *Table) parts(key []int) (parts []part, exact bool) {
	exact = true
	seen := map[*ForeignKey]bool{}
	for _, c := range key {
		if fk := t.columns[c].foreignKey; fk != nil {
			if seen[fk] {
				continue
			}
			seen[fk] = true
			if len(fk.fixed) > 0 || slices.ContainsFunc(fk.Columns, func(other int) bool { return !slices.Contains(key, other) }) {
				exact = false
			}
			parts = append(parts, part{size: uint64(fk.count()), column: -1, foreignKey: fk})
		} else if d := t.Columns[c].Domain; d != nil {
			parts = append(parts, part{size: d.Size, column: c})
		}
	}
	return parts, exact
}

// makeUnique reports whether a key now never repeats in the first size rows.
func (t *Table) makeUnique(key []int) (size uint64, ok bool) {
	if t.isUnique(key) {
		return maxProduct, true // thanks to an earlier key
	}
	parts, exact := t.parts(key)
	var free []part
	widest := part{}
	for _, p := range parts {
		if p.foreignKey != nil {
			if p.foreignKey.enum == nil && len(p.foreignKey.fixed) == 0 {
				free = append(free, p)
			}
		} else if t.columns[p.column].enum == nil {
			free = append(free, p)
			if p.size >= widest.size {
				widest = p
			}
		}
	}
	if len(free) == 0 {
		return 0, false
	}
	if widest.size > 0 && widest.size >= uint64(t.computed) {
		t.columns[widest.column].serial = true
		return widest.size, true
	}

	// No column has enough values on its own, so combine them.
	total := product(free)
	if total == 0 {
		return 0, false
	}
	step := uint64(float64(total)*goldenRatio) | 1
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
	return total, exact && total >= uint64(t.computed)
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

// dropDuplicates keeps up to limit rows that repeat none of the keys.
func (t *Table) dropDuplicates(keys [][]int, limit int) {
	seen := make([]map[string]bool, len(keys))
	for i := range seen {
		seen[i] = map[string]bool{}
	}
	kept := make([]int, 0, limit)
	values := make([]string, len(keys))
rows:
	for row := 0; row < t.computed && len(kept) < limit; row++ {
		for i, key := range keys {
			// NULL never counts as a duplicate, and has the empty tuple.
			values[i], _ = t.tuple(key, row)
			if seen[i][values[i]] {
				continue rows
			}
		}
		for i, v := range values {
			if v != "" {
				seen[i][v] = true
			}
		}
		kept = append(kept, row)
	}
	t.kept = kept
}

// tuple returns several values of a row as one. It is not ok if any is NULL.
func (t *Table) tuple(columns []int, row int) (string, bool) {
	var b strings.Builder
	for _, c := range columns {
		v, ok := t.value(c, row)
		if !ok {
			return "", false
		}
		fmt.Fprintf(&b, "%d:%s", len(v), v)
	}
	return b.String(), true
}

// Len returns the number of rows.
func (t *Table) Len() int {
	switch {
	case t.Existing != nil:
		return len(t.Existing)
	case t.kept != nil:
		return len(t.kept)
	}
	return t.computed
}

// Value returns a value of the n-th row. It is not ok if the value is NULL.
func (t *Table) Value(column, n int) (value string, ok bool) {
	return t.value(column, t.row(n))
}

// row returns the number that the values of the n-th row are computed from.
func (t *Table) row(n int) int {
	if t.kept != nil {
		return t.kept[n]
	}
	return n
}

// position is the opposite of row.
func (t *Table) position(row int) int {
	if t.kept != nil {
		n, _ := slices.BinarySearch(t.kept, row)
		return n
	}
	return row
}

func (t *Table) value(column, row int) (string, bool) {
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
	nullable := c.Nullable && !p.pinned
	if fk := p.foreignKey; fk != nil {
		random := t.random(len(t.Columns)+slices.Index(t.ForeignKeys, fk), row)
		if nullable && random%nullEvery == 0 {
			return "", false
		}
		if parent, ok := t.parentRow(fk, row, random/nullEvery, nullable); ok {
			return fk.Parent.value(fk.ParentColumns[slices.Index(fk.Columns, column)], parent)
		}
		if nullable {
			return "", false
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
		position, distinct = uint64(row), uint64(max(t.computed, 1))
	case p.enum != nil:
		position, distinct = p.enum.digit(row), size
	case nullable && random%nullEvery == 0:
		return "", false
	default:
		distinct = min(uint64(max(t.Rows/rowsPerValue, minDistinct)), size)
		position = random / nullEvery % distinct
	}
	if c.Domain.Spread {
		position *= max(size/distinct, 1)
	}
	return c.Domain.Format(position % size), true
}

// parentRow returns the row that fk points to. It is not ok if there is none.
func (t *Table) parentRow(fk *ForeignKey, row int, random uint64, nullable bool) (int, bool) {
	if fk.enum != nil {
		return fk.at(int(fk.enum.digit(row))), true
	}
	var matches []int // the positions to pick from, if not all of them
	count := fk.count()
	if len(fk.fixed) > 0 {
		matches = t.matches(fk, row)
		count = len(matches)
	}
	if fk.Parent == t {
		// Only point to earlier rows, which makes a tree. A row that has none
		// points to itself if it must not be NULL.
		own := t.position(row)
		if len(fk.fixed) > 0 {
			var found bool
			count, found = slices.BinarySearch(matches, own)
			if count == 0 && !nullable {
				return row, found
			}
		} else {
			count = own
			if count == 0 && !nullable {
				return row, true
			}
		}
	}
	if count == 0 {
		return 0, false
	}
	n := int(random % uint64(count))
	if matches != nil {
		n = matches[n]
	}
	return fk.at(n), true
}

// matches returns the parents that have the values of the fixed columns.
func (t *Table) matches(fk *ForeignKey, row int) []int {
	columns, parentColumns := make([]int, len(fk.fixed)), make([]int, len(fk.fixed))
	for i, f := range fk.fixed {
		columns[i], parentColumns[i] = fk.Columns[f], fk.ParentColumns[f]
	}
	if fk.matches == nil {
		fk.matches = map[string][]int{}
		for n := range fk.count() {
			if v, ok := fk.Parent.tuple(parentColumns, fk.at(n)); ok {
				fk.matches[v] = append(fk.matches[v], n)
			}
		}
	}
	v, ok := t.tuple(columns, row)
	if !ok {
		return nil
	}
	return fk.matches[v]
}

// count returns how many rows fk can point to.
func (fk *ForeignKey) count() int {
	if fk.Parent.Existing != nil {
		return len(fk.usable)
	}
	return fk.Parent.Len()
}

// at returns the number of the n-th row that fk can point to.
func (fk *ForeignKey) at(n int) int {
	if fk.Parent.Existing != nil {
		return fk.usable[n]
	}
	return fk.Parent.row(n)
}

// missing counts the rows for which fk points to nothing.
func (t *Table) missing(fk *ForeignKey) int {
	if t.Existing != nil || fk.decides && len(fk.fixed) == 0 && fk.count() > 0 {
		return 0 // always right
	}
	parents := map[string]bool{}
	if fk.canCompute() {
		for n := range fk.count() {
			if v, ok := fk.Parent.tuple(fk.ParentColumns, fk.at(n)); ok {
				parents[v] = true
			}
		}
	}
	missing := 0
	for n := range t.Len() {
		if v, ok := t.tuple(fk.Columns, t.row(n)); ok && !parents[v] {
			missing++
		}
	}
	return missing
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
