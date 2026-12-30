// Package plan describes how a query reads its tables, for every engine.
package plan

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
