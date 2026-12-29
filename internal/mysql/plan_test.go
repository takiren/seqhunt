package mysql

import (
	"reflect"
	"testing"

	"github.com/takiren/seqhunt/internal/plan"
)

func testSchema() *schema {
	return &schema{
		database: "db",
		columns: map[string]map[string]bool{
			"users":  {"id": true, "name": true},
			"orders": {"id": true, "user_id": true, "status": true},
		},
		viewTables: []tableRef{{table: "orders", alias: "vo"}},
	}
}

func TestScans(t *testing.T) {
	const (
		selectUsers  = "/* select#1 */ select 1 from `db`.`users` `u`"
		selectOrders = "/* select#1 */ select 1 from `db`.`orders`"
	)
	tests := []struct {
		name string
		json string
		note string
		want []plan.Scan
	}{
		{
			name: "alias, condition and filter",
			json: `{"query_block": {"select_id": 1, "table": {"table_name": "u", "access_type": "ref", "key": "PRIMARY",
				"used_key_parts": ["id"], "ref": ["db.o.user_id"], "attached_condition": "(` + "`db`.`u`.`name`" + ` = '1')"}}}`,
			note: selectUsers,
			want: []plan.Scan{{Table: "users", Type: plan.IndexScan, Indexes: []string{"PRIMARY"}, Condition: "id = o.user_id", Filter: "(u.name = '1')"}},
		},
		{
			name: "index merge",
			json: `{"table": {"table_name": "u", "access_type": "index_merge", "key": "union(a,intersect(b,PRIMARY))"}}`,
			note: selectUsers,
			want: []plan.Scan{{Table: "users", Type: plan.IndexScan, Indexes: []string{"a", "b", "PRIMARY"}}},
		},
		{
			name: "skip scan",
			json: `{"table": {"table_name": "orders", "access_type": "range", "key": "i", "used_key_parts": ["user_id", "status"], "using_index_for_skip_scan": true}}`,
			note: selectOrders,
			want: []plan.Scan{{Table: "orders", Type: plan.FullIndexScan, Indexes: []string{"i"}}},
		},
		{
			name: "loose scan of a range",
			json: `{"table": {"table_name": "orders", "access_type": "range", "key": "i", "used_key_parts": ["user_id"], "using_index_for_group_by": true,
				"attached_condition": "(` + "`db`.`orders`.`user_id`" + ` > 5)"}}`,
			note: selectOrders,
			want: []plan.Scan{{Table: "orders", Type: plan.IndexScan, Indexes: []string{"i"}, Filter: "(orders.user_id > 5)"}},
		},
		{
			name: "range checked for each record",
			json: `{"table": {"table_name": "u", "access_type": "ALL", "possible_keys": ["PRIMARY"], "range_checked_for_each_record": "index map: 0x1"}}`,
			note: selectUsers,
			want: []plan.Scan{{Table: "users", Type: plan.IndexScan, Indexes: []string{"PRIMARY"}}},
		},
		{
			name: "update through the primary key",
			json: `{"table": {"update": true, "table_name": "users", "access_type": "index", "key": "PRIMARY"}}`,
			note: "update `db`.`users` set `db`.`users`.`name` = '1'",
			want: []plan.Scan{{Table: "users", Type: plan.SeqScan}},
		},
		{
			name: "update in the order of the primary key",
			json: `{"ordering_operation": {"table": {"update": true, "table_name": "users", "access_type": "index", "key": "PRIMARY"}}}`,
			note: "update `db`.`users` set `db`.`users`.`name` = '1' order by `db`.`users`.`id`",
			want: []plan.Scan{{Table: "users", Type: plan.FullIndexScan, Indexes: []string{"PRIMARY"}}},
		},
		{
			name: "inserted table and derived table",
			json: `{"table": {"insert": true, "table_name": "users", "access_type": "ALL"}, "insert_from": {"table": {"table_name": "d", "access_type": "ALL",
				"materialized_from_subquery": {"query_block": {"select_id": 2, "table": {"table_name": "orders", "access_type": "ALL"}}}}}}`,
			note: "insert into `db`.`users` /* select#1 */ select 1 from (/* select#2 */ select 1 from `db`.`orders`) `d`",
			want: []plan.Scan{{Table: "orders", Type: plan.SeqScan}},
		},
		{
			name: "same alias in two SELECTs",
			json: `{"query_block": {"select_id": 1, "table": {"table_name": "x", "access_type": "ALL"},
				"attached_subqueries": [{"query_block": {"select_id": 2, "table": {"table_name": "x", "access_type": "index", "key": "i"}}}]}}`,
			note: "/* select#1 */ select 1 from `db`.`users` `x` where (/* select#2 */ select 1 from `db`.`orders` `x`)",
			want: []plan.Scan{{Table: "users", Type: plan.SeqScan}, {Table: "orders", Type: plan.FullIndexScan, Indexes: []string{"i"}}},
		},
		{
			name: "same alias in one SELECT",
			json: `{"nested_loop": [{"table": {"table_name": "x", "access_type": "ALL", "used_columns": ["user_id"]}}, {"table": {"table_name": "x", "access_type": "ALL", "used_columns": ["name"]}}]}`,
			note: "/* select#1 */ select 1 from `db`.`users` `x` semi join (`db`.`orders` `x`)",
			want: []plan.Scan{{Table: "orders", Type: plan.SeqScan}, {Table: "users", Type: plan.SeqScan}},
		},
		{
			name: "table of a view",
			json: `{"table": {"table_name": "v", "access_type": "ALL", "materialized_from_subquery": {"query_block": {"select_id": 2, "table": {"table_name": "vo", "access_type": "ALL"}}}}}`,
			note: "/* select#1 */ select 1 from `db`.`v`",
			want: []plan.Scan{{Table: "orders", Type: plan.SeqScan}},
		},
		{
			name: "recursive CTE",
			json: `{"query_block": {"select_id": 3, "nested_loop": [{"table": {"table_name": "c", "access_type": "ALL"}}, {"table": {"table_name": "o", "access_type": "ref", "key": "i"}}]}}`,
			note: "with recursive `c` as (/* select#2 */ select 1 union all /* select#3 */ select 1 from `c` join `db`.`orders` `o`) /* select#1 */ select 1 from `c`",
			want: []plan.Scan{{Table: "orders", Type: plan.IndexScan, Indexes: []string{"i"}}},
		},
		{
			name: "MAX from the end of an index",
			json: `{"query_block": {"select_id": 1, "message": "No matching min/max row"}}`,
			note: selectOrders,
			want: []plan.Scan{{Table: "orders", Type: plan.IndexScan}},
		},
		{
			name: "no table",
			json: `{"query_block": {"select_id": 1, "message": "No tables used"}}`,
			note: "/* select#1 */ select 1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := testSchema().scans([]byte(tt.json), tt.note, "")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("\n got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// A plan without a table must not look like a query that reads nothing.
func TestScansFailsWhenATableIsMissing(t *testing.T) {
	for name, tt := range map[string]struct{ json, note string }{
		"message":        {`{"query_block": {"select_id": 1, "message": "no matching row in const table"}}`, "/* select#1 */ select 1 from `db`.`users`"},
		"no message":     {`{"query_block": {"select_id": 1}}`, "/* select#1 */ select 1 from `db`.`users`"},
		"unknown alias":  {`{"table": {"table_name": "z", "access_type": "ALL"}}`, "/* select#1 */ select 1"},
		"unknown access": {`{"table": {"table_name": "users", "access_type": "magic"}}`, "/* select#1 */ select 1 from `db`.`users`"},
	} {
		if scans, err := testSchema().scans([]byte(tt.json), tt.note, ""); err == nil {
			t.Errorf("%s: got %+v, want an error", name, scans)
		}
	}
}

// MySQL prints only the target of a DELETE, so the query has to help.
func TestScansFindsAliasInQuery(t *testing.T) {
	got, err := testSchema().scans(
		[]byte(`{"nested_loop": [{"table": {"table_name": "q", "access_type": "ALL"}}, {"table": {"delete": true, "table_name": "users", "access_type": "eq_ref", "key": "PRIMARY"}}]}`),
		"delete from `db`.`users` where (`db`.`q`.`status` = '1')",
		"DELETE FROM users WHERE id IN (SELECT q.user_id FROM orders AS q WHERE q.status = '1')")
	if err != nil {
		t.Fatal(err)
	}
	want := []plan.Scan{{Table: "orders", Type: plan.SeqScan}, {Table: "users", Type: plan.IndexScan, Indexes: []string{"PRIMARY"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %+v\nwant %+v", got, want)
	}
}
