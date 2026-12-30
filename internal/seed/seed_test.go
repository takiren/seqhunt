package seed

import (
	"fmt"
	"testing"
)

func domain(size uint64) *Domain {
	return &Domain{Size: size, Format: func(n uint64) string { return fmt.Sprint(n) }}
}

func idTable(name string, rows int) *Table {
	return &Table{Name: name, Rows: rows, Columns: []Column{{Name: "id", Domain: domain(1 << 31)}}}
}

// check fails if a foreign key points to nothing.
func check(t *testing.T, tables ...*Table) {
	t.Helper()
	tuple := func(tab *Table, columns []int, row int) (string, bool) {
		s := ""
		for _, c := range columns {
			v, ok := tab.Value(c, row)
			if !ok {
				return "", false
			}
			s += v + ","
		}
		return s, true
	}
	for _, tab := range tables {
		for _, fk := range tab.ForeignKeys {
			parents := map[string]bool{}
			for row := range fk.Parent.Len() {
				v, _ := tuple(fk.Parent, fk.ParentColumns, row)
				parents[v] = true
			}
			for row := range tab.Len() {
				if v, ok := tuple(tab, fk.Columns, row); ok && !parents[v] {
					t.Fatalf("%s: row %d points to the missing %s %q", tab.Name, row, fk.Parent.Name, v)
				}
			}
		}
	}
}

func TestCircles(t *testing.T) {
	for _, nullable := range []bool{true, false} {
		a, b := idTable("a", 200), idTable("b", 300)
		a.Columns = append(a.Columns, Column{Name: "b_id", Nullable: nullable}, Column{Name: "parent_id", Nullable: nullable})
		b.Columns = append(b.Columns, Column{Name: "a_id", Nullable: nullable})
		a.ForeignKeys = []*ForeignKey{
			{Columns: []int{1}, Parent: b, ParentColumns: []int{0}},
			{Columns: []int{2}, Parent: a, ParentColumns: []int{0}},
		}
		b.ForeignKeys = []*ForeignKey{{Columns: []int{1}, Parent: a, ParentColumns: []int{0}}}
		Prepare([]*Table{a, b})
		check(t, a, b)
		if _, ok := a.Value(2, 0); ok == nullable {
			t.Errorf("nullable %t: the first row has a parent: %t", nullable, ok)
		}
	}
}

// The columns of a primary key refer to each other and never end at a value.
func TestCircleWithoutValues(t *testing.T) {
	a, b := idTable("a", 10), idTable("b", 10)
	a.ForeignKeys = []*ForeignKey{{Columns: []int{0}, Parent: b, ParentColumns: []int{0}}}
	b.ForeignKeys = []*ForeignKey{{Columns: []int{0}, Parent: a, ParentColumns: []int{0}}}
	Prepare([]*Table{a, b})
	if _, ok := a.Value(0, 5); !ok {
		t.Error("got NULL")
	}
}

// Comments refer to a parent of the same tenant.
func TestTenantTree(t *testing.T) {
	tenants := idTable("tenants", 10)
	comments := &Table{
		Name: "comments", Rows: 2000,
		Columns: []Column{{Name: "tenant_id"}, {Name: "id", Domain: domain(1 << 31)}, {Name: "parent_id", Nullable: true}},
	}
	comments.ForeignKeys = []*ForeignKey{
		{Columns: []int{0}, Parent: tenants, ParentColumns: []int{0}},
		{Columns: []int{0, 2}, Parent: comments, ParentColumns: []int{0, 1}},
	}
	Prepare([]*Table{comments, tenants})
	check(t, comments, tenants)
}

func TestExistingParent(t *testing.T) {
	one, two := "admin", "guest"
	roles := &Table{Name: "roles", Columns: []Column{{Name: "code"}}, Existing: [][]*string{{&one}, {&two}}}
	users := idTable("users", 100)
	users.Columns = append(users.Columns, Column{Name: "role"})
	users.ForeignKeys = []*ForeignKey{{Columns: []int{1}, Parent: roles, ParentColumns: []int{0}}}
	Prepare([]*Table{users, roles})
	check(t, users, roles)
}

func TestNothingToPointTo(t *testing.T) {
	code := "a"
	empty := idTable("empty", 0)
	codes := &Table{Name: "codes", Columns: []Column{{Name: "code", Nullable: true}}, Existing: [][]*string{{nil}, {&code}}}
	child := &Table{Name: "child", Rows: 100, Columns: []Column{
		{Name: "empty_id", Nullable: true, Domain: domain(1 << 31)}, {Name: "code", Domain: domain(1 << 31)},
	}}
	child.ForeignKeys = []*ForeignKey{
		{Columns: []int{0}, Parent: empty, ParentColumns: []int{0}},
		{Columns: []int{1}, Parent: codes, ParentColumns: []int{0}},
	}
	Prepare([]*Table{child, empty, codes})
	for row := range child.Len() {
		if _, ok := child.Value(0, row); ok {
			t.Fatalf("row %d points into an empty table", row)
		}
		if v, _ := child.Value(1, row); v != "a" {
			t.Fatalf("row %d has the code %q", row, v)
		}
	}
}
