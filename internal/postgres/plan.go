package postgres

import (
	"regexp"
	"strings"

	"github.com/takiren/seqhunt/internal/plan"
)

// node is a node of EXPLAIN (FORMAT JSON).
type node struct {
	NodeType           string `json:"Node Type"`
	ParentRelationship string `json:"Parent Relationship"`
	RelationName       string `json:"Relation Name"`
	IndexName          string `json:"Index Name"`
	IndexCond          string `json:"Index Cond"`
	RecheckCond        string `json:"Recheck Cond"`
	OrderBy            string `json:"Order By"`
	Filter             string `json:"Filter"`
	Plans              []node `json:"Plans"`
}

// index is what scans has to know about an index.
type index struct {
	BTree   bool
	Partial bool
	// LeadingColumn is empty if the first key is an expression.
	LeadingColumn string
}

// indexes maps an index name to the indexes with that name in any schema.
type indexes map[string][]index

// scans returns the table scans in the tree under n.
func scans(n node, ix indexes) []plan.Scan {
	var found []plan.Scan
	children := n.Plans

	switch n.NodeType {
	case "Seq Scan":
		found = append(found, plan.Scan{Table: n.RelationName, Type: plan.SeqScan, Filter: n.Filter})
	case "Index Scan", "Index Only Scan":
		found = append(found, plan.Scan{
			Table:     n.RelationName,
			Type:      indexScanType(ix.narrows(n)),
			Indexes:   []string{n.IndexName},
			Condition: n.IndexCond,
			Filter:    n.Filter,
		})
	case "Bitmap Heap Scan":
		scan := plan.Scan{Table: n.RelationName, Condition: n.RecheckCond, Filter: n.Filter}
		children = nil
		for _, child := range n.Plans {
			if child.ParentRelationship != "Outer" {
				children = append(children, child) // a subquery, not the bitmap
				continue
			}
			scan.Type = indexScanType(ix.narrows(child))
			scan.Indexes = bitmapIndexes(child)
		}
		found = append(found, scan)
	}

	for _, child := range children {
		found = append(found, scans(child, ix)...)
	}
	return found
}

func indexScanType(narrows bool) plan.ScanType {
	if narrows {
		return plan.IndexScan
	}
	return plan.FullIndexScan
}

func bitmapIndexes(n node) []string {
	if n.IndexName != "" {
		return []string{n.IndexName}
	}
	var names []string
	for _, child := range n.Plans {
		names = append(names, bitmapIndexes(child)...)
	}
	return names
}

// narrows reports whether an index node reads only a part of its index.
func (ix indexes) narrows(n node) bool {
	switch n.NodeType {
	case "BitmapAnd": // one selective index is enough
		for _, child := range n.Plans {
			if ix.narrows(child) {
				return true
			}
		}
		return false
	case "BitmapOr": // every branch has to be selective
		for _, child := range n.Plans {
			if !ix.narrows(child) {
				return false
			}
		}
		return true
	}

	if n.OrderBy != "" { // nearest neighbor search, such as pgvector
		return true
	}
	for _, idx := range ix[n.IndexName] {
		if idx.Partial {
			return true
		}
		if n.IndexCond == "" {
			continue
		}
		// PostgreSQL also uses a btree on (a, b) for "b = $1", and then has to
		// walk all of it.
		if !idx.BTree || idx.LeadingColumn == "" || mentions(n.IndexCond, idx.LeadingColumn) {
			return true
		}
	}
	return false
}

// mentions reports whether column appears in cond as a whole identifier.
func mentions(cond, column string) bool {
	if strings.HasPrefix(column, `"`) {
		return strings.Contains(cond, column)
	}
	return regexp.MustCompile(`(^|[^\w$"'])` + regexp.QuoteMeta(column) + `($|[^\w$"'])`).MatchString(cond)
}
