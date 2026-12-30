package seed

import (
	"fmt"
	"testing"
)

func domain(size uint64) *Domain {
	return &Domain{Size: size, Format: func(n uint64) string { return fmt.Sprint(n) }}
}

func idTable(name string, rows int) *Table {
	return &Table{Name: name, Rows: rows, Columns: []Column{{Name: "id", Domain: domain(1 << 31)}}, Keys: [][]int{{0}}}
}

// check fails if a key repeats or a foreign key points to nothing.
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
		for _, key := range tab.Keys {
			seen := map[string]bool{}
			for row := range tab.Len() {
				v, ok := tuple(tab, key, row)
				if !ok || seen[v] {
					t.Fatalf("%s: key %v is NULL or repeats %q in row %d", tab.Name, key, v, row)
				}
				seen[v] = true
			}
		}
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

func wantLen(t *testing.T, tab *Table, want int) {
	t.Helper()
	if got := tab.Len(); got != want {
		t.Errorf("%s has %d rows, want %d", tab.Name, got, want)
	}
}

func TestLinkTable(t *testing.T) {
	for _, tt := range []struct{ rows, want int }{{50, 50}, {600, 600}, {5000, 600}} {
		users, roles := idTable("users", 30), idTable("roles", 20)
		link := &Table{
			Name: "user_roles", Rows: tt.rows, Columns: []Column{{Name: "user_id"}, {Name: "role_id"}}, Keys: [][]int{{0, 1}},
			ForeignKeys: []*ForeignKey{
				{Columns: []int{0}, Parent: users, ParentColumns: []int{0}},
				{Columns: []int{1}, Parent: roles, ParentColumns: []int{0}},
			},
		}
		if got := Prepare([]*Table{link, users, roles}); (len(got) > 0) != (tt.want < tt.rows) {
			t.Errorf("warnings: %q", got)
		}
		check(t, link, users, roles)
		wantLen(t, link, tt.want)
	}
}

// The primary key of profiles is its foreign key, and avatars points to that.
func TestOneToOneChain(t *testing.T) {
	users, profiles, avatars := idTable("users", 100), idTable("profiles", 500), idTable("avatars", 40)
	profiles.ForeignKeys = []*ForeignKey{{Columns: []int{0}, Parent: users, ParentColumns: []int{0}}}
	avatars.ForeignKeys = []*ForeignKey{{Columns: []int{0}, Parent: profiles, ParentColumns: []int{0}}}
	Prepare([]*Table{avatars, profiles, users})
	check(t, users, profiles, avatars)
	wantLen(t, profiles, 100)
	wantLen(t, avatars, 40)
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
		Name: "comments", Rows: 2000, Keys: [][]int{{0, 1}},
		Columns: []Column{{Name: "tenant_id"}, {Name: "id", Domain: domain(1 << 31)}, {Name: "parent_id", Nullable: true}},
	}
	comments.ForeignKeys = []*ForeignKey{
		{Columns: []int{0}, Parent: tenants, ParentColumns: []int{0}},
		{Columns: []int{0, 2}, Parent: comments, ParentColumns: []int{0, 1}},
	}
	Prepare([]*Table{comments, tenants})
	check(t, comments, tenants)
	wantLen(t, comments, 2000)
}

// Both keys need the same small columns, so some rows have to go. Children
// must not point to those.
func TestOverlappingKeys(t *testing.T) {
	small := &Table{
		Name: "small", Rows: 100, Keys: [][]int{{0, 1}, {1, 2}},
		Columns: []Column{{Name: "a", Domain: domain(12)}, {Name: "b", Domain: domain(12)}, {Name: "c", Domain: domain(12)}},
	}
	child := &Table{
		Name: "child", Rows: 500, Columns: []Column{{Name: "a"}, {Name: "b"}},
		ForeignKeys: []*ForeignKey{{Columns: []int{0, 1}, Parent: small, ParentColumns: []int{0, 1}}},
	}
	Prepare([]*Table{child, small})
	check(t, small, child)
	if small.Len() < 50 {
		t.Errorf("only %d of 100 rows are left", small.Len())
	}
}

func TestExistingParent(t *testing.T) {
	one, two := "admin", "guest"
	roles := &Table{Name: "roles", Columns: []Column{{Name: "code"}}, Keys: [][]int{{0}}, Existing: [][]*string{{&one}, {&two}}}
	users := idTable("users", 100)
	users.Columns = append(users.Columns, Column{Name: "role"})
	users.ForeignKeys = []*ForeignKey{{Columns: []int{1}, Parent: roles, ParentColumns: []int{0}}}
	Prepare([]*Table{users, roles})
	check(t, users, roles)
}
