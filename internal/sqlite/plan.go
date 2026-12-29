package sqlite

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/takiren/seqhunt/internal/plan"
)

// line is a row of EXPLAIN QUERY PLAN. Its id is an address in the bytecode.
type line struct {
	id, parent int
	detail     string
}

// op is an instruction of the bytecode that EXPLAIN shows.
type op struct {
	code       string
	p1, p2, p3 int
	p4         string
}

// program is the bytecode of a query.
//
// EXPLAIN QUERY PLAN prints aliases, and one alias can mean different tables in
// different subqueries. So take the table from the bytecode instead: find the
// instruction that starts the loop of a line, and see what its cursor opened.
type program struct {
	ops    []op
	schema schema
}

// What SQLite calls the key of a table in EXPLAIN QUERY PLAN. These keys are the
// table itself and have no name.
const (
	rowidKey   = "INTEGER PRIMARY KEY"
	primaryKey = "PRIMARY KEY" // of a table WITHOUT ROWID
)

var (
	// opens are the instructions that make p1 a cursor.
	opens = words("OpenRead OpenWrite ReopenIdx OpenEphemeral OpenAutoindex OpenDup OpenPseudo SorterOpen VOpen")
	// stored are those of them that open a table or an index at page p2.
	stored = words("OpenRead OpenWrite ReopenIdx")
	// starts are the instructions that begin a loop over the cursor p1.
	starts = words("Rewind Last SeekRowid NotExists SeekGE SeekGT SeekLE SeekLT VFilter")
	// probes look up one key.
	probes       = words("Found NotFound NoConflict SeekRowid NotExists")
	rowidLookups = words("SeekRowid NotExists")
	// conditions are the other instructions that may jump to p2 to skip a row,
	// except for IfPos, which counts the OFFSET.
	conditions = words(`Goto If IfNot IsNull NotNull IsType IfNullRow Eq Ne Lt Le Gt Ge ElseEq
		Found NotFound NoConflict IfNoHope Filter RowSetTest IfNotZero VFilter
		SeekGE SeekGT SeekLE SeekLT IdxGE IdxGT IdxLE IdxLT Rewind Last`)

	searchLine = regexp.MustCompile(`^(SCAN|SEARCH) `)
	inLine     = regexp.MustCompile(`^USING (INDEX .*|ROWID SEARCH ON TABLE .*) FOR IN-OPERATOR$`)
	orBranch   = regexp.MustCompile(`^INDEX \d+$`)
	constants  = regexp.MustCompile(`^SCAN (CONSTANT ROW|\d+ CONSTANT ROWS?|\d+-ROW VALUES CLAUSE)$`)
	// structure matches the lines that read no table themselves.
	structure = regexp.MustCompile(`^(CO-ROUTINE .*|MATERIALIZE .*|COMPOUND QUERY|LEFT-MOST SUBQUERY|UNION ALL` +
		`|(UNION|INTERSECT|EXCEPT) USING TEMP B-TREE|MERGE \(.*\)|LEFT|RIGHT|SETUP|RECURSIVE STEP` +
		`|(CORRELATED )?(LIST|SCALAR) SUBQUERY \d+|REUSE (LIST )?SUBQUERY \d+|USE TEMP B-TREE FOR .*` +
		`|MULTI-INDEX OR|INDEX \d+|RIGHT-JOIN .*|CREATE BLOOM FILTER|BLOOM FILTER ON .*)$`)
)

func words(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(s) {
		set[w] = true
	}
	return set
}

// scans returns the table reads of the program that lines describe.
func (p *program) scans(lines []line) ([]plan.Scan, error) {
	var found []plan.Scan
	explained := map[int]bool{} // cursors, by the instruction that opened them
	ors := map[int]int{}        // the scan in found, by the id of MULTI-INDEX OR
	address := p.addresses(lines)

	for n, l := range lines {
		at := address[n]
		if at < 0 || at >= len(p.ops) {
			return nil, unexpected(l)
		}
		if p.isNoOp(at) || structure.MatchString(l.detail) {
			continue
		}

		start := -1
		or, isBranch := orOf(lines, l)
		switch {
		case inLine.MatchString(l.detail):
			// The line of an index comes before the table is opened, and that
			// of the rowid comes after.
			open := at
			if p.ops[open].code != "OpenRead" {
				open--
			}
			if open < 0 || p.ops[open].code != "OpenRead" {
				return nil, unexpected(l)
			}
			// Otherwise it is a loop, which readsLeft finds.
			if p.isProbed(open) {
				start = open
			}
		case !searchLine.MatchString(l.detail):
			return nil, unexpected(l)
		case strings.Contains(l.detail, " USING AUTOMATIC "):
			// readsLeft finds the scan that builds this index.
		case isBranch:
			start = p.startOfBranch(address[lineOf(lines, l.parent)], at, l.detail)
			if start < 0 {
				return nil, unexpected(l)
			}
		case strings.Contains(l.detail, " USING ") || strings.Contains(l.detail, " VIRTUAL TABLE INDEX "):
			if p.isCount(at) {
				start = at - 2
			} else if start = p.startOfSearch(at, l.detail); start < 0 {
				return nil, unexpected(l)
			}
		default:
			end := len(p.ops)
			if n+1 < len(lines) {
				end = address[n+1]
			}
			var ok bool
			if start, ok = p.startOfScan(at, end); !ok && !constants.MatchString(l.detail) && !isRecursive(lines, l) {
				return nil, unexpected(l)
			}
		}
		if start < 0 {
			continue
		}

		scan, ok, err := p.judge(start, l)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		explained[p.opened(start)] = true
		if i, seen := ors[or]; isBranch && seen {
			found[i] = merge(found[i], scan)
			continue
		}
		if isBranch {
			ors[or] = len(found)
		}
		found = append(found, scan)
	}
	return p.readsLeft(found, explained)
}

func unexpected(l line) error {
	return fmt.Errorf("cannot understand this line of EXPLAIN QUERY PLAN: %s", l.detail)
}

// addresses maps lines to the instructions that follow them in ops. The ids
// count the lines as instructions too, but plain EXPLAIN leaves them out,
// except for this one kind.
func (p *program) addresses(lines []line) []int {
	at := make([]int, len(lines))
	missing := 0
	for n, l := range lines {
		at[n] = l.id - missing
		if !strings.HasPrefix(l.detail, "BLOOM FILTER ON ") {
			missing++
		}
	}
	return at
}

func lineOf(lines []line, id int) int {
	return slices.IndexFunc(lines, func(l line) bool { return l.id == id })
}

// orOf returns the id of the outermost MULTI-INDEX OR that l is a branch of.
func orOf(lines []line, l line) (int, bool) {
	or, found := 0, false
	for {
		branch := lineOf(lines, l.parent)
		if branch < 0 || !orBranch.MatchString(lines[branch].detail) {
			return or, found
		}
		parent := lineOf(lines, lines[branch].parent)
		if parent < 0 {
			return or, found
		}
		l = lines[parent]
		or, found = l.id, true
	}
}

// isRecursive reports whether l may read the rows of the previous step of a
// recursive CTE, which is not a table.
func isRecursive(lines []line, l line) bool {
	parent := lineOf(lines, l.parent)
	return parent >= 0 && lines[parent].detail == "RECURSIVE STEP"
}

// isNoOp reports whether the instruction only runs when a foreign key is
// already violated, which one statement cannot see.
func (p *program) isNoOp(at int) bool {
	for _, o := range p.ops[:at] {
		if o.code == "FkIfZero" && at < o.p2 {
			return true
		}
	}
	return false
}

// opened returns the instruction that opened the cursor of the one at i, or i
// itself if that is what it does.
func (p *program) opened(i int) int {
	for j := i; j >= 0; j-- {
		if opens[p.ops[j].code] && p.ops[j].p1 == p.ops[i].p1 {
			return j
		}
	}
	return -1
}

// isTemporary reports whether the cursor of the instruction at i reads data that
// the query made itself, such as a materialized CTE.
func (p *program) isTemporary(i int) bool {
	open := p.opened(i)
	return open >= 0 && !stored[p.ops[open].code]
}

// object returns the table or index that the cursor of the instruction at i
// reads.
func (p *program) object(i int) (object, bool) {
	open := p.opened(i)
	if open < 0 || p.isTemporary(i) {
		return object{}, false
	}
	o, ok := p.schema.objects[page{p.ops[open].p3, p.ops[open].p2}]
	return o, ok
}

// key returns what SQLite calls the key of the table that the instruction at i
// reads. A table WITHOUT ROWID is opened like an index, with a description of
// its key.
func (p *program) key(i int) string {
	if strings.HasPrefix(p.ops[p.opened(i)].p4, "k(") {
		return primaryKey
	}
	return rowidKey
}

// isCount reports whether a count(*) without a loop comes right before at.
func (p *program) isCount(at int) bool {
	return at >= 2 && p.ops[at-1].code == "Close" && p.ops[at-2].code == "Count"
}

// startOfScan finds the instruction that starts the loop of a line without a
// condition. It must come right after the line. It returns -1 and true if the
// line reads a subquery.
func (p *program) startOfScan(at, end int) (int, bool) {
	if p.isCount(at) {
		return at - 2, true
	}
	for i := at; i < end; i++ {
		switch code := p.ops[i].code; {
		case code == "Integer" || code == "Null" || code == "InitCoroutine":
		case code == "Yield":
			return -1, true
		case starts[code]:
			return i, true
		default:
			return -1, false
		}
	}
	return -1, false
}

// startOfSearch finds the instruction that starts the loop of a line with a
// condition. Subqueries in the condition come first, but they open their own
// cursors after the line.
func (p *program) startOfSearch(at int, detail string) int {
	virtual := strings.Contains(detail, " VIRTUAL TABLE INDEX ")
	for i := at; i < len(p.ops); i++ {
		if !starts[p.ops[i].code] || p.opened(i) >= at {
			continue
		}
		if virtual {
			if p.ops[i].code == "VFilter" {
				return i
			}
		} else if _, ok := p.object(i); ok {
			return i
		}
	}
	return -1
}

// startOfBranch is startOfSearch for a branch of MULTI-INDEX OR. Its line comes
// after its loop has started. An index is opened first of all in the branch,
// and the table was opened before it.
func (p *program) startOfBranch(branch, at int, detail string) int {
	onTable := strings.Contains(detail, " USING "+rowidKey) || strings.Contains(detail, " USING "+primaryKey)
	for i := branch; i < at; i++ {
		if !onTable && opens[p.ops[i].code] {
			return i
		}
		if onTable && starts[p.ops[i].code] && p.opened(i) < branch {
			return i
		}
	}
	return -1
}

// isProbed reports whether the cursor opened at open is used to look up keys.
func (p *program) isProbed(open int) bool {
	for i := open; i < len(p.ops); i++ {
		if probes[p.ops[i].code] && p.opened(i) == open {
			return true
		}
	}
	return false
}

// judge turns a line into a scan. It returns false if the line reads no table.
func (p *program) judge(start int, l line) (plan.Scan, bool, error) {
	detail := strings.TrimSuffix(l.detail, " LEFT-JOIN")
	if p.ops[start].code == "VFilter" {
		return p.judgeVirtual(start, l, detail)
	}
	if p.isTemporary(start) {
		return plan.Scan{}, false, nil
	}
	o, ok := p.object(start)
	if !ok {
		return plan.Scan{}, false, unexpected(l)
	}
	name, marker := o.index, " INDEX "+o.index
	if name == "" {
		name = p.key(start)
		marker = " USING " + name
	}
	if inLine.MatchString(detail) {
		return plan.Scan{Table: o.table, Type: plan.IndexScan, Indexes: []string{name}}, true, nil
	}
	condition, named := after(detail, marker)
	if !named {
		if o.index == "" { // the table itself, in the order of its key
			return p.judgeTable(start, o.table, detail), true, nil
		}
		// The bytecode and the line disagree. Do not guess.
		return plan.Scan{}, false, unexpected(l)
	}

	scan := plan.Scan{
		Table: o.table, Type: plan.FullIndexScan, Indexes: []string{name},
		Condition: strings.TrimSpace(condition),
	}
	switch {
	case o.partial:
		scan.Type = plan.IndexScan
	case strings.HasPrefix(scan.Condition, "(ANY("): // a skip-scan
	case scan.Condition != "":
		scan.Type = plan.IndexScan
	case strings.HasPrefix(detail, "SEARCH ") && p.stopsEarly(start, false): // min() or max()
		scan.Type = plan.IndexScan
	}
	return scan, true, nil
}

// judgeTable judges a line that names no index. SQLite reads the table in the
// order of its key then, but it does not say whether the query needs that.
// "ORDER BY id LIMIT 10" is fine and has to look different from a filter
// without an index, so check whether the loop stops early.
func (p *program) judgeTable(start int, table, detail string) plan.Scan {
	scan := plan.Scan{Table: table, Type: plan.SeqScan}
	if strings.HasPrefix(detail, "SEARCH ") { // min() or max(), which takes one row
		if p.stopsEarly(start, false) {
			scan.Type = plan.IndexScan
		}
	} else if p.stopsEarly(start, true) {
		scan.Type = plan.FullIndexScan
	}
	if scan.Type != plan.SeqScan {
		scan.Indexes = []string{p.key(start)}
	}
	return scan
}

// judgeVirtual judges a scan of a virtual table. Only its module knows what the
// plan means, so this covers the ones that come with SQLite.
func (p *program) judgeVirtual(start int, l line, detail string) (plan.Scan, bool, error) {
	v, ok := p.schema.virtual[p.ops[p.opened(start)].p4]
	if !ok {
		return plan.Scan{}, false, nil // a function such as json_each
	}
	number, constraints, _ := strings.Cut(detail[strings.LastIndex(detail, " VIRTUAL TABLE INDEX ")+len(" VIRTUAL TABLE INDEX "):], ":")
	narrows := false
	switch v.module {
	case "fts5":
		narrows = constraints != ""
	case "rtree", "rtree_i32":
		narrows = number == "1" || constraints != "" // 1 is a lookup by id
	default:
		return plan.Scan{}, false, fmt.Errorf("cannot tell how the virtual table module %q reads %s: %s", v.module, v.name, l.detail)
	}
	if !narrows {
		return plan.Scan{Table: v.name, Type: plan.SeqScan}, true, nil
	}
	return plan.Scan{Table: v.name, Type: plan.IndexScan, Indexes: []string{v.module}}, true, nil
}

// stopsEarly reports whether the loop that begins at start ends after a number
// of rows, because of a LIMIT or min(), and takes every row it reads until
// then. With a filter it could still read the whole table. A join by rowid can
// drop rows too, but mostly finds the parent of each row, so joins allows it.
func (p *program) stopsEarly(start int, joins bool) bool {
	next := -1
	for i := start + 1; i < len(p.ops) && next < 0; i++ {
		o := p.ops[i]
		if (o.code == "Next" || o.code == "Prev") && o.p1 == p.ops[start].p1 && start < o.p2 && o.p2 <= i {
			next = i
		}
	}
	if next < 0 {
		return false
	}
	stop := -1
	for i := start + 1; i < next && stop < 0; i++ {
		if o := p.ops[i]; (o.code == "DecrJumpZero" || o.code == "Goto") && o.p2 > next {
			stop = i
		}
	}
	if stop < 0 {
		return false
	}
	for _, o := range p.ops[start+1 : stop] {
		if !conditions[o.code] && (joins || !rowidLookups[o.code]) || o.p2 <= stop || o.p2 > next {
			continue
		}
		// A LEFT JOIN without a match goes on with NULLs and drops no row.
		if (starts[o.code] || strings.HasPrefix(o.code, "Idx")) && p.ops[o.p2].code == "IfPos" {
			continue
		}
		return false
	}
	return true
}

// readsLeft adds the reads that EXPLAIN QUERY PLAN does not mention: building
// an automatic index, "INSERT INTO a SELECT * FROM b" between equal tables,
// walking the subquery of an IN, and DELETE without WHERE.
func (p *program) readsLeft(found []plan.Scan, explained map[int]bool) ([]plan.Scan, error) {
	for i, o := range p.ops {
		var read object
		switch o.code {
		case "Clear":
			read = p.schema.objects[page{o.p2, o.p1}]
			if read.index != "" {
				continue // the indexes go together with their table
			}
		case "Rewind", "Last":
			open := p.opened(i)
			if open < 0 || p.ops[open].code != "OpenRead" || explained[open] || p.isProbed(open) || p.isNoOp(i) {
				continue
			}
			var ok bool
			if read, ok = p.object(i); !ok {
				return nil, fmt.Errorf("the query reads page %d, which is not in the schema", p.ops[open].p2)
			}
		}
		// SQLite reads sqlite_sequence by itself for AUTOINCREMENT.
		if read.table == "" || read.table == "sqlite_sequence" {
			continue
		}
		scan := plan.Scan{Table: read.table, Type: plan.SeqScan}
		if read.index != "" {
			scan.Type = plan.FullIndexScan
			scan.Indexes = []string{read.index}
			if read.partial {
				scan.Type = plan.IndexScan
			}
		}
		known := slices.ContainsFunc(found, func(s plan.Scan) bool {
			return s.Table == scan.Table && (s.Type == plan.SeqScan || s.Type == scan.Type)
		})
		if !known {
			found = append(found, scan)
		}
	}
	return found, nil
}

// merge joins two branches of an OR into one scan, which is as bad as the worse.
func merge(a, b plan.Scan) plan.Scan {
	if b.Type != plan.IndexScan {
		a.Type = b.Type
	}
	a.Indexes = append(a.Indexes, b.Indexes...)
	a.Condition += " OR " + b.Condition
	return a
}

func after(s, marker string) (string, bool) {
	i := strings.LastIndex(s, marker)
	if i < 0 {
		return "", false
	}
	return s[i+len(marker):], true
}
