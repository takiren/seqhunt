// Package plan classifies the scans in a PostgreSQL query plan.
package plan

import (
	"regexp"
	"strings"
)

// ScanType tells how a table is read.
type ScanType string

const (
	// SeqScan reads the whole table.
	SeqScan ScanType = "seq_scan"
	// FullIndexScan walks an index without narrowing it down by its leading
	// column. This is fine for "ORDER BY id LIMIT 10", but it also hides
	// filters that have no index of their own.
	FullIndexScan ScanType = "full_index_scan"
	// IndexScan uses an index to find the rows.
	IndexScan ScanType = "index_scan"
)

// Scan is one read of a table.
type Scan struct {
	Table     string   `json:"table" yaml:"table"`
	Type      ScanType `json:"type" yaml:"type"`
	Indexes   []string `json:"indexes,omitempty" yaml:"indexes,omitempty"`
	Condition string   `json:"condition,omitempty" yaml:"condition,omitempty"`
	Filter    string   `json:"filter,omitempty" yaml:"filter,omitempty"`
}

// Node is a node of EXPLAIN (FORMAT JSON).
type Node struct {
	NodeType           string `json:"Node Type"`
	ParentRelationship string `json:"Parent Relationship"`
	RelationName       string `json:"Relation Name"`
	IndexName          string `json:"Index Name"`
	IndexCond          string `json:"Index Cond"`
	RecheckCond        string `json:"Recheck Cond"`
	OrderBy            string `json:"Order By"`
	Filter             string `json:"Filter"`
	Plans              []Node `json:"Plans"`
}

// Index is what Scans has to know about an index.
type Index struct {
	BTree   bool
	Partial bool
	// LeadingColumn is empty if the first key is an expression.
	LeadingColumn string
}

// Indexes maps an index name to the indexes with that name in any schema.
type Indexes map[string][]Index

// Scans returns the table scans in the tree under n.
func Scans(n Node, indexes Indexes) []Scan {
	var scans []Scan
	children := n.Plans

	switch n.NodeType {
	case "Seq Scan":
		scans = append(scans, Scan{Table: n.RelationName, Type: SeqScan, Filter: n.Filter})
	case "Index Scan", "Index Only Scan":
		scans = append(scans, Scan{
			Table:     n.RelationName,
			Type:      indexScanType(indexes.narrows(n)),
			Indexes:   []string{n.IndexName},
			Condition: n.IndexCond,
			Filter:    n.Filter,
		})
	case "Bitmap Heap Scan":
		scan := Scan{Table: n.RelationName, Condition: n.RecheckCond, Filter: n.Filter}
		children = nil
		for _, child := range n.Plans {
			if child.ParentRelationship != "Outer" {
				children = append(children, child) // a subquery, not the bitmap
				continue
			}
			scan.Type = indexScanType(indexes.narrows(child))
			scan.Indexes = bitmapIndexes(child)
		}
		scans = append(scans, scan)
	}

	for _, child := range children {
		scans = append(scans, Scans(child, indexes)...)
	}
	return scans
}

func indexScanType(narrows bool) ScanType {
	if narrows {
		return IndexScan
	}
	return FullIndexScan
}

func bitmapIndexes(n Node) []string {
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
func (ix Indexes) narrows(n Node) bool {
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
	for _, index := range ix[n.IndexName] {
		if index.Partial {
			return true
		}
		if n.IndexCond == "" {
			continue
		}
		// PostgreSQL also uses a btree on (a, b) for "b = $1", and then has to
		// walk all of it.
		if !index.BTree || index.LeadingColumn == "" || mentions(n.IndexCond, index.LeadingColumn) {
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
