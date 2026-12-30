// Package endtoend runs the seqhunt command against real databases.
// The tests need sqlc, and all but the SQLite ones need Docker.
package endtoend

import (
	"bytes"
	"encoding/json"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/takiren/seqhunt/cmd"
	"github.com/takiren/seqhunt/internal/report"
)

var update = flag.Bool("update", false, "rewrite the expected reports")

func execute(t *testing.T, args ...string) []byte {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := cmd.NewRootCmd()
	root.SetArgs(append([]string{"execute"}, args...))
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("seqhunt: %v\n%s", err, &stderr)
	}
	return stdout.Bytes()
}

const (
	index = report.StatusIndexScan
	full  = report.StatusFullIndexScan
	seq   = report.StatusSeqScan
	none  = report.StatusNoScan
)

type statusTest struct {
	dir  string
	args []string
	want map[string]report.Status
}

// The expected verdicts are written by hand here, not taken from a golden file.
func TestPostgreSQLStatus(t *testing.T) {
	testStatus(t, []statusTest{
		{dir: "select_indexed_column", want: map[string]report.Status{"GetEmployeesByAge": index}},
		{dir: "select_unindexed_column", want: map[string]report.Status{"GetEmployeesByAge": seq}},
		{dir: "index_usage", want: map[string]report.Status{
			"GetUser":             index,
			"GetUserByEmailOrID":  index,
			"GetUserByLowerName":  index,
			"ListUserOrders":      index,
			"ListUnshippedOrders": index,
			"ListUsersPage":       full,
			// The primary key only sorts here, it does not help the filter.
			"ListUsersByNameSorted": full,
			// status is the second column of its index.
			"ListOrdersByStatus": full,
			"ListOrdersByNote":   seq,
			"ListUsersWithNote":  seq,
		}},
		{dir: "mutations", want: map[string]report.Status{
			"CreateUser":        none,
			"RenameUser":        index,
			"RenameUsersByName": seq,
			"DeleteUser":        index,
			"DeleteUsersByName": seq,
		}},
		// The down migrations drop the index, so these fail if they are applied.
		{dir: "migrations_goose", want: map[string]report.Status{"GetEmployeesByAge": index}},
		{dir: "migrations_golang_migrate", want: map[string]report.Status{"GetEmployeesByAge": index}},
		{dir: "migrations_dbmate", want: map[string]report.Status{"GetEmployeesByAge": index}},
		// The oldest supported version, with every kind of index scan disabled.
		{
			dir: "select_indexed_column",
			args: []string{
				"--image", "postgres:16-alpine", "--set", "enable_seqscan=on",
				"--set", "enable_indexscan=off", "--set", "enable_bitmapscan=off",
			},
			want: map[string]report.Status{"GetEmployeesByAge": seq},
		},
	})
}

func testStatus(t *testing.T, tests []statusTest) {
	t.Helper()
	for _, tt := range tests {
		name := tt.dir
		if tt.args != nil {
			name += "_with_flags"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"-i", filepath.Join(tt.dir, "sqlc.yml"), "-f", "json"}, tt.args...)
			var rep report.Report
			if err := json.Unmarshal(execute(t, args...), &rep); err != nil {
				t.Fatal(err)
			}
			got := map[string]report.Status{}
			for _, q := range rep.Queries {
				got[q.Name] = q.Status
			}
			if !maps.Equal(got, tt.want) {
				t.Errorf("statuses:\n got %v\nwant %v", got, tt.want)
			}
		})
	}
}

// TestReport compares whole reports with golden files.
// Run "go test ./internal/endtoend -run Report -update" to rewrite them.
func TestPostgreSQLReport(t *testing.T) { testReport(t, "mutations") }

func testReport(t *testing.T, dir string) {
	t.Helper()
	for format, file := range map[string]string{
		"json":     "report.json",
		"yaml":     "report.yaml",
		"markdown": "report.md",
	} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			output := filepath.Join(t.TempDir(), file)
			stdout := execute(t, "-i", filepath.Join(dir, "sqlc.yml"), "-f", format, "-o", output)
			if len(stdout) != 0 {
				t.Errorf("wrote to stdout despite --output: %s", stdout)
			}
			got, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			golden := filepath.Join(dir, "expected", file)
			if *update {
				if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("report differs from %s:\n%s", golden, got)
			}
		})
	}
}
