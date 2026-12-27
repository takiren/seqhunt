package endtoend

import (
	"testing"

	"github.com/takiren/seqhunt/internal/report"
)

// The expected verdicts are written by hand here, not taken from a golden file.
func TestMySQLStatus(t *testing.T) {
	indexUsage := map[string]report.Status{
		"GetUser":            index,
		"GetUserByEmailOrID": index,
		"GetUserByLowerName": index,
		"ListUserOrders":     index,
		"ListUsersPage":      full,
		// The primary key only sorts here, it does not help the filter.
		"ListUsersByNameSorted": full,
		// status is the second column of its index, which has all it needs.
		"ListOrdersByStatus": full,
		"ListOrdersByNote":   seq,
		"ListUsersWithNote":  seq,
		// The lookup of the user must not hide the scan of the orders.
		"JoinWithNote":         seq,
		"JoinAll":              seq,
		"ListUsersByIDs":       index,
		"ListUsersByPlan":      index,
		"ListUsersByAge":       index,
		"ListUsersBornBetween": index,
		"ListNewUsers":         index,
		"GetUserByToken":       index,
		"SearchUsers":          index,
		// The pattern starts with a wildcard.
		"ListUsersContaining": seq,
		// Without an email, all users are read.
		"ListUsersByOptionalEmail": seq,
		"ListUsersWithQuestion":    index,
		"MaxUserID":                index,
		"CountOrders":              index,
		"GetUserOfNote":            seq,
		"GetUserOfOrder":           index,
		"ListUsersNamedLikeNote":   seq,
		"GetLastOrder":             index,
		"ListIDs":                  seq,
		"ListBusyUsers":            index,
		"CountUserOrders":          index,
		"GetUserTotal":             index,
		"GetLink":                  index,
		"GetLog":                   index,
		"ListLogs":                 seq,
	}
	testStatus(t, []statusTest{
		{dir: "mysql_index_usage", want: indexUsage},
		{dir: "mysql_mutations", want: map[string]report.Status{
			"CreateUser":          none,
			"UpsertUser":          none,
			"ReplaceUser":         none,
			"CopyOrders":          seq,
			"CopyOrder":           index,
			"RenameUser":          index,
			"RenameUsersByName":   seq,
			"RenameFirstUsers":    full,
			"RenameUserOfNote":    seq,
			"NameUsersByNote":     index,
			"DeleteUser":          index,
			"DeleteUsersByName":   seq,
			"DeleteAllUsers":      seq,
			"DeleteUsersWithNote": seq,
			"DeleteUsersOfOrders": seq,
			"DeleteUserOfOrder":   index,
		}},
		// The down migrations drop the index, so these fail if they are applied.
		{dir: "mysql_migrations", want: map[string]report.Status{
			"GetEmployeesByAgeGoose":         index,
			"GetEmployeesByAgeGolangMigrate": index,
			"GetEmployeesByAgeDbmate":        index,
		}},
		// The oldest supported series.
		{
			dir:  "mysql_index_usage",
			args: []string{"--image", "mysql:8.0", "--set", "sort_buffer_size=65536", "--set", "sql_mode=ANSI_QUOTES"},
			want: indexUsage,
		},
	})
}

func TestMySQLReport(t *testing.T) { testReport(t, "mysql_mutations") }
