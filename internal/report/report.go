// Package report holds the result of a run and renders it.
package report

import "github.com/takiren/seqhunt/internal/plan"

// Status is the verdict on a query: its worst scan.
type Status string

const (
	StatusSeqScan       = Status(plan.SeqScan)
	StatusFullIndexScan = Status(plan.FullIndexScan)
	StatusIndexScan     = Status(plan.IndexScan)
	// StatusNoScan means that the query reads no table, like a plain INSERT.
	StatusNoScan Status = "no_scan"
	// StatusError means that the database could not plan the query.
	StatusError Status = "error"
)

// Report is the result of a run.
type Report struct {
	Engines []Engine `json:"engines" yaml:"engines"`
	Summary Summary  `json:"summary" yaml:"summary"`
	Queries []Query  `json:"queries" yaml:"queries"`
}

// Engine tells what planned the queries.
type Engine struct {
	Name     string            `json:"name" yaml:"name"`
	Image    string            `json:"image,omitempty" yaml:"image,omitempty"`
	Settings map[string]string `json:"settings" yaml:"settings"`
	// SeedRows is how many rows each table got by default, or 0 if the tables
	// were empty. SeedTables holds the exceptions.
	SeedRows   int            `json:"seed_rows,omitempty" yaml:"seed_rows,omitempty"`
	SeedTables map[string]int `json:"seed_tables,omitempty" yaml:"seed_tables,omitempty"`
}

// Summary counts queries by status.
type Summary struct {
	Total         int `json:"total" yaml:"total"`
	SeqScan       int `json:"seq_scan" yaml:"seq_scan"`
	FullIndexScan int `json:"full_index_scan" yaml:"full_index_scan"`
	IndexScan     int `json:"index_scan" yaml:"index_scan"`
	NoScan        int `json:"no_scan" yaml:"no_scan"`
	Error         int `json:"error" yaml:"error"`
}

// Query is the result for one query.
type Query struct {
	Engine  string      `json:"engine" yaml:"engine"`
	Name    string      `json:"name" yaml:"name"`
	File    string      `json:"file" yaml:"file"`
	Command string      `json:"command" yaml:"command"`
	Status  Status      `json:"status" yaml:"status"`
	SQL     string      `json:"sql" yaml:"sql"`
	Scans   []plan.Scan `json:"scans" yaml:"scans"`
	Error   string      `json:"error,omitempty" yaml:"error,omitempty"`
}

// Add judges q from its scans and error, and appends it.
func (r *Report) Add(q Query) {
	q.Status = judge(q)
	if q.Scans == nil {
		q.Scans = []plan.Scan{} // an empty list, not null
	}
	r.Queries = append(r.Queries, q)

	r.Summary.Total++
	switch q.Status {
	case StatusSeqScan:
		r.Summary.SeqScan++
	case StatusFullIndexScan:
		r.Summary.FullIndexScan++
	case StatusIndexScan:
		r.Summary.IndexScan++
	case StatusNoScan:
		r.Summary.NoScan++
	case StatusError:
		r.Summary.Error++
	}
}

func judge(q Query) Status {
	if q.Error != "" {
		return StatusError
	}
	found := map[plan.ScanType]bool{}
	for _, s := range q.Scans {
		found[s.Type] = true
	}
	for _, t := range []plan.ScanType{plan.SeqScan, plan.FullIndexScan, plan.IndexScan} {
		if found[t] {
			return Status(t)
		}
	}
	return StatusNoScan
}
