package mysql

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/takiren/seqhunt/internal/plan"
)

// tableNode is a "table" of EXPLAIN FORMAT=JSON.
type tableNode struct {
	Name         string   `json:"table_name"` // the alias, if there is one
	AccessType   string   `json:"access_type"`
	PossibleKeys []string `json:"possible_keys"`
	Key          string   `json:"key"`
	KeyParts     []string `json:"used_key_parts"`
	Ref          []string `json:"ref"`
	UsedColumns  []string `json:"used_columns"`

	IndexCondition    string `json:"index_condition"`
	AttachedCondition string `json:"attached_condition"`

	Insert  bool `json:"insert"`
	Replace bool `json:"replace"`
	Update  bool `json:"update"`
	Delete  bool `json:"delete"`

	// These are true or a text with details.
	RangeChecked any `json:"range_checked_for_each_record"`
	SkipScan     any `json:"using_index_for_skip_scan"`
	GroupBy      any `json:"using_index_for_group_by"`

	Materialized json.RawMessage `json:"materialized_from_subquery"`
}

// reader collects the scans of one plan.
type reader struct {
	schema *schema
	note   note
	// written holds the tables that the query names itself.
	written []tableRef
	scans   []plan.Scan
	// seen holds the tables that the plan shows.
	seen map[string]bool
	// messages holds, by SELECT, why MySQL did not plan it.
	messages []message
}

type message struct {
	selectID int
	text     string
}

// scans returns the table scans in the output of EXPLAIN FORMAT=JSON for query.
// SHOW WARNINGS has the rewritten query.
func (s *schema) scans(explained []byte, rewritten, query string) ([]plan.Scan, error) {
	r := &reader{schema: s, note: parseNote(rewritten, s.database), written: s.tablesIn(query), seen: map[string]bool{}}
	if err := r.walk(explained, 1, false); err != nil {
		return nil, err
	}
	for _, m := range r.messages {
		for _, ref := range r.note.tables[m.selectID] {
			if s.columns[ref.table] == nil {
				continue // a view, whose tables are shown on their own
			}
			switch m.text {
			case "Select tables optimized away", "No matching min/max row":
				// MIN or MAX that takes one entry from an end of an index.
				r.seen[ref.table] = true
				r.scans = append(r.scans, plan.Scan{Table: ref.table, Type: plan.IndexScan})
			case "Deleting all rows":
				r.seen[ref.table] = true
				r.scans = append(r.scans, plan.Scan{Table: ref.table, Type: plan.SeqScan})
			default:
				return nil, fmt.Errorf("MySQL did not plan how to read %s: %s", ref.table, m.text)
			}
		}
	}
	// Better fail than call a query good because a table is missing.
	for _, refs := range r.note.tables {
		for _, ref := range refs {
			if s.columns[ref.table] != nil && !r.seen[ref.table] {
				return nil, fmt.Errorf("MySQL left %s out of the plan", ref.table)
			}
		}
	}
	return r.scans, nil
}

// walk looks for tables in every part of the plan, because MySQL has many
// places for them.
func (r *reader) walk(data json.RawMessage, selectID int, ordered bool) error {
	var list []json.RawMessage
	if json.Unmarshal(data, &list) == nil {
		for _, item := range list {
			if err := r.walk(item, selectID, ordered); err != nil {
				return err
			}
		}
		return nil
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(data, &object) != nil {
		return nil // a plain value
	}

	if id, ok := object["select_id"]; ok {
		if err := json.Unmarshal(id, &selectID); err != nil {
			return err
		}
	}
	if raw, ok := object["message"]; ok {
		m := message{selectID: selectID}
		if err := json.Unmarshal(raw, &m.text); err != nil {
			return err
		}
		if m.text != "No tables used" {
			r.messages = append(r.messages, m)
		}
	}

	var keys []string
	for key := range object {
		keys = append(keys, key)
	}
	// Maps have no order. Show the main query before its subqueries.
	slices.SortFunc(keys, func(a, b string) int {
		aSub, bSub := strings.HasSuffix(a, "_subqueries"), strings.HasSuffix(b, "_subqueries")
		if aSub != bSub {
			if aSub {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	})
	for _, key := range keys {
		if key == "table" {
			if err := r.readTable(object[key], selectID, ordered); err != nil {
				return err
			}
		}
		if err := r.walk(object[key], selectID, ordered || key == "ordering_operation"); err != nil {
			return err
		}
	}
	return nil
}

func (r *reader) readTable(data json.RawMessage, selectID int, ordered bool) error {
	var n tableNode
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	if n.Materialized != nil || strings.HasPrefix(n.Name, "<") {
		return nil // a temporary table
	}
	table, err := r.resolve(n, selectID)
	if err != nil || table == "" {
		return err
	}
	for name := range strings.SplitSeq(table, " or ") {
		r.seen[name] = true
	}
	if n.Insert || n.Replace {
		return nil // written, not read
	}

	scan := plan.Scan{
		Table:     table,
		Condition: r.clean(n.condition()),
		Filter:    r.clean(n.AttachedCondition),
	}
	if scan.Type, err = n.scanType(ordered); err != nil {
		return err
	}
	switch {
	case scan.Type == plan.SeqScan:
	case n.RangeChecked != nil:
		scan.Indexes = n.PossibleKeys
	default:
		scan.Indexes = indexNames(n.Key)
	}
	r.scans = append(r.scans, scan)
	return nil
}

func (n tableNode) scanType(ordered bool) (plan.ScanType, error) {
	switch n.AccessType {
	case "ALL":
		// MySQL picks an index again for each row of the table before.
		if n.RangeChecked != nil {
			return plan.IndexScan, nil
		}
		return plan.SeqScan, nil
	case "index":
		// An UPDATE reads the whole table through its primary key, which is the
		// table itself in InnoDB. That is only useful to sort the rows.
		if (n.Update || n.Delete) && !ordered {
			return plan.SeqScan, nil
		}
		return plan.FullIndexScan, nil
	case "range":
		// These jump from one value of the leading column to the next. A
		// condition on that column is what limits them.
		if (n.SkipScan != nil || n.GroupBy != nil) &&
			(len(n.KeyParts) == 0 || !strings.Contains(n.AttachedCondition, "."+quote(n.KeyParts[0]))) {
			return plan.FullIndexScan, nil
		}
		return plan.IndexScan, nil
	case "system", "const", "eq_ref", "ref", "ref_or_null", "fulltext", "index_merge", "unique_subquery", "index_subquery":
		return plan.IndexScan, nil
	}
	return "", fmt.Errorf("unknown access type %q for table %s", n.AccessType, n.Name)
}

// condition describes what MySQL looks up in the index.
func (n tableNode) condition() string {
	var parts []string
	if n.AccessType != "fulltext" && n.AccessType != "range" && len(n.Ref) <= len(n.KeyParts) {
		for i, ref := range n.Ref {
			parts = append(parts, n.KeyParts[i]+" = "+ref)
		}
	}
	if n.IndexCondition != "" {
		parts = append(parts, n.IndexCondition)
	}
	return strings.Join(parts, " and ")
}

var plainName = regexp.MustCompile("^`[A-Za-z_][A-Za-z0-9_]*`$")

// clean hides what seqhunt itself put into the query, and makes the condition
// as readable as those of other databases.
func (r *reader) clean(condition string) string {
	condition = strings.NewReplacer(
		quote(r.schema.database)+".", "",
		r.schema.database+".", "",
		opaque, "?",
	).Replace(condition)
	var out strings.Builder
	end := 0
	for _, t := range tokenize(condition) {
		if t.kind == identifier && plainName.MatchString(t.text) {
			out.WriteString(condition[end:t.pos] + unquote(t.text))
			end = t.pos + len(t.text)
		}
	}
	return out.String() + condition[end:]
}

var indexMerge = regexp.MustCompile(`\w+\(|\)`)

// indexNames splits the key of an index merge, like "union(a,intersect(b,c))".
func indexNames(key string) []string {
	if key == "" {
		return nil
	}
	if !strings.HasSuffix(key, ")") {
		return []string{key}
	}
	return strings.Split(indexMerge.ReplaceAllString(key, ""), ",")
}

// resolve returns the real name of a table in the plan, or "" if it is no
// table, like a CTE that refers to itself.
func (r *reader) resolve(n tableNode, selectID int) (string, error) {
	find := func(refs []tableRef) []string {
		var names []string
		for _, ref := range refs {
			if ref.alias == n.Name && r.schema.columns[ref.table] != nil && !slices.Contains(names, ref.table) {
				names = append(names, ref.table)
			}
		}
		return names
	}
	names := find(r.note.tables[selectID])
	if len(names) == 0 {
		// MySQL can move a table to another SELECT. It does not show the
		// definition of a view, nor what an UPDATE or DELETE reads in an
		// "IN (SELECT ...)".
		all := slices.Concat(r.schema.viewTables, r.written)
		for _, refs := range r.note.tables {
			all = append(all, refs...)
		}
		names = find(all)
	}
	if len(names) == 0 {
		if r.note.derived[n.Name] {
			return "", nil
		}
		return "", fmt.Errorf("unknown table %s in the plan", n.Name)
	}
	if len(names) > 1 {
		// Two SELECTs used the same alias before MySQL merged them.
		fits := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
			return slices.ContainsFunc(n.UsedColumns, func(column string) bool { return !r.schema.columns[name][column] })
		})
		if len(fits) > 0 {
			names = fits
		}
		slices.Sort(names)
	}
	return strings.Join(names, " or "), nil
}

// tableRef is a table in a FROM clause.
type tableRef struct{ table, alias string }

// tablesIn finds the tables in a query that MySQL did not rewrite. It takes any
// word after a table for an alias, which does no harm: no table in a plan is
// called "WHERE".
func (s *schema) tablesIn(query string) []tableRef {
	var refs []tableRef
	tokens := withoutComments(tokenize(query))
	for i, t := range tokens {
		name := unquote(t.text)
		if t.kind != word && t.kind != identifier || s.columns[name] == nil {
			continue
		}
		refs = append(refs, tableRef{table: name, alias: name})
		next := at(tokens, i+1)
		if next.is("AS") {
			next = at(tokens, i+2)
		}
		if next.kind == word || next.kind == identifier {
			refs = append(refs, tableRef{table: name, alias: unquote(next.text)})
		}
	}
	return refs
}

// note is what a query rewritten by MySQL tells about its tables.
type note struct {
	tables  map[int][]tableRef // by SELECT
	derived map[string]bool    // names that may belong to a CTE or the like
}

var selectMarker = regexp.MustCompile(`^/\* select#(\d+) \*/$`)

// parseNote finds the tables in a query that MySQL printed. There, a table is
// always `database`.`table`, followed by its alias if it has one. Every SELECT
// starts with a comment like /* select#1 */.
func parseNote(query, database string) note {
	result := note{tables: map[int][]tableRef{}, derived: map[string]bool{}}
	type scope struct{ selectID, depth int }
	scopes := []scope{{selectID: 1, depth: -1}}
	depth := 0
	leave := func(depth int) {
		for len(scopes) > 1 && scopes[len(scopes)-1].depth >= depth {
			scopes = scopes[:len(scopes)-1]
		}
	}

	var tokens []token
	for _, t := range tokenize(query) {
		if t.kind != comment || selectMarker.MatchString(t.text) {
			tokens = append(tokens, t)
		}
	}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch {
		case t.kind == comment:
			leave(depth) // the other side of a UNION
			s := scope{depth: depth}
			_, _ = fmt.Sscan(selectMarker.FindStringSubmatch(t.text)[1], &s.selectID)
			scopes = append(scopes, s)
		case t.is("("):
			depth++
		case t.is(")"):
			leave(depth)
			depth--
		case t.kind == identifier:
			// Read a whole name, such as `database`.`table`.`column`.
			names := []string{unquote(t.text)}
			for at(tokens, i+1).is(".") && at(tokens, i+2).kind == identifier {
				names = append(names, unquote(tokens[i+2].text))
				i += 2
			}
			if len(names) == 1 {
				result.derived[names[0]] = true
			}
			if len(names) != 2 || names[0] != database {
				continue
			}
			ref := tableRef{table: names[1], alias: names[1]}
			if next := at(tokens, i+1); next.kind == identifier && !at(tokens, i+2).is(".") {
				ref.alias = unquote(next.text)
				i++
			}
			id := scopes[len(scopes)-1].selectID
			result.tables[id] = append(result.tables[id], ref)
		}
	}
	return result
}

func unquote(name string) string {
	return strings.ReplaceAll(strings.Trim(name, "`"), "``", "`")
}
