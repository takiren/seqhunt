package endtoend

import (
	"io"
	"strings"
	"testing"

	"github.com/takiren/seqhunt/cmd"
	"github.com/takiren/seqhunt/internal/report"
)

func TestMixedEnginesStatus(t *testing.T) {
	testStatus(t, []statusTest{
		{dir: "mixed_engines", want: map[string]report.Status{"GetEmployee": index, "GetEmployeesByAge": seq}},
		{
			dir:  "mixed_engines",
			args: []string{"--engine", "sqlite", "--set", "automatic_index=on"},
			want: map[string]report.Status{"GetEmployeesByAge": seq},
		},
	})
}

// These flags are rejected before any container starts.
func TestMixedEnginesRejectsFlags(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--set", "a=b"}, "--engine"},
		{[]string{"--image", "postgres:16-alpine"}, "--engine"},
		{[]string{"--engine", "sqlite", "--image", "sqlite"}, "needs no container"},
		{[]string{"--engine", "mysql"}, "no package to analyze"},
		{[]string{"--engine", "oracle"}, "unknown engine"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			root := cmd.NewRootCmd()
			root.SetArgs(append([]string{"execute", "-i", "mixed_engines/sqlc.yml"}, tt.args...))
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			if err := root.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got error %v, want one with %q", err, tt.want)
			}
		})
	}
}
