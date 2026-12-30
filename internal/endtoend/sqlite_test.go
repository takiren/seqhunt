package endtoend

import (
	"testing"

	"github.com/takiren/seqhunt/internal/report"
)

func TestSQLiteStatus(t *testing.T) {
	usage := map[string]report.Status{
		"GetUser":             index,
		"GetUserByEmailOrID":  index,
		"GetUserByLowerName":  index,
		"ListUsersByIDs":      index,
		"ListUserOrders":      index,
		"ListUnshippedOrders": index,
		"ListUsersPage":       full,
		// The table is in the order of its id already, but these read all of it.
		"ListUsers":           seq,
		"ListUsersByNamePage": seq,
		// status is the second column of its index.
		"ListOrderUserIDsByStatus": full,
		"ListOrdersByNote":         seq,
		"ListUsersWithNote":        seq,
		// SQLite would build an automatic index for this join.
		"ListOrdersNamedAfterUsers": seq,
		"GetSetting":                index,
		"SearchDocuments":           index,
		"ListOrderTree":             index,
	}
	testStatus(t, []statusTest{
		{dir: "sqlite_index_usage", want: usage},
		// An automatic index does not count as one.
		{dir: "sqlite_index_usage", args: []string{"--set", "automatic_index=on"}, want: usage},
		{dir: "sqlite_mutations", want: map[string]report.Status{
			"CreateUser":        none,
			"CountName":         none,
			"CopyNames":         index,
			"RenameUser":        index,
			"RenameUsersByName": seq,
			"DeleteUser":        index,
			"DeleteUsersByName": seq,
			"DeleteUsers":       seq,
		}},
		// The down migrations drop the index, so these fail if they are applied.
		{dir: "sqlite_migrations_goose", want: map[string]report.Status{"GetEmployeesByAge": index}},
		{dir: "sqlite_migrations_golang_migrate", want: map[string]report.Status{"GetEmployeesByAge": index}},
		{dir: "sqlite_migrations_dbmate", want: map[string]report.Status{"GetEmployeesByAge": index}},
	})
}

func TestSQLiteReport(t *testing.T) { testReport(t, "sqlite_mutations") }
